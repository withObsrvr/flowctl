---
layout: docs
title: Portable stdio pipelines
permalink: /portable-stdio-reference.html
---

# Portable stdio pipelines (experimental)

Flowctl can execute a nebu-compatible pipeline without gRPC component servers by using `spec.driver: stdio`.

This is an **opt-in experimental process driver**. The existing gRPC pipeline remains the default. This driver is designed for trusted, installed command-line processors with a portable stream interface.

## Example

```yaml
apiVersion: flowctl/v1
kind: Pipeline
metadata:
  name: portable-transfer-demo
spec:
  driver: stdio
  sources:
    - id: fixture
      command: ["cat", "examples/portable/transfers.ndjson"]
  processors:
    - id: usdc
      command: ["jq", "-c", "select(.asset == \"USDC\")"]
  sinks:
    - id: save
      command: ["tee", "portable-output.ndjson"]
```

Run:

```sh
flowctl validate examples/portable/pipeline.yaml
flowctl run examples/portable/pipeline.yaml
```

The source and transforms write records on stdout; the sink consumes stdin. In this example, `tee` writes the result to disk and its own stdout is discarded by the runner. Each stage's stderr remains visible for diagnostics.

## Execution guarantees

- Exactly **one source**, **zero or more processors**, and **one sink** in a **linear chain**.
- Commands are executed **directly**, not through an implicit shell; explicit shell commands are possible but must be trusted and reviewed.
- Stage processes run concurrently and use kernel pipes for bounded backpressure. Sink stages launch before upstream sources.
- A shared run identifier is provided through `FLOWCTL_RUN_ID`/`NEBU_RUN_ID`; component IDs through `FLOWCTL_COMPONENT_ID`/`NEBU_COMPONENT_ID`.
- All components must exit zero for the pipeline to succeed. Any nonzero exit cancels the other stages.
- SIGINT/SIGTERM cancellation is propagated to subprocesses, with forced termination after a short grace period.
- The embedded flowctl control plane records a persistent **pipeline-level** run ID and running/completed/failed/stopped state, using BoltDB unless `--no-persistence` is selected. `flowctl pipelines` can inspect the run while the control plane is available and persisted run history across subsequent invocations.

## Scope

- Stdio runs local executables in a linear chain. OCI images, distributed placement, and fan-in or fan-out are outside this driver.
- Pipe contents can be raw XDR or NDJSON. Decode XDR with a Nebu origin or another decoder before sending JSON to jq.
- For compatible stages, Flowctl reads Nebu's status stream separately from the data pipe. Delivery receipts add independent evidence for bounded runs.

## Run Nebu with checkpointed SQLite

Use Flowctl v0.2.0, a current registry build of `token-transfer` linked
against Nebu v0.8.1 or later, and `sqlite-sink` v0.1.1 or later. Install
both processor binaries with Nebu. If the sink installer reports v0.1.0,
the registry cache may still hold the old entry.

Configure `token-transfer` as the first stage with explicit network and RPC
settings. Omit `--last` and fixed ledger flags so Flowctl can assign a new
range when it resumes. A filter can sit between the source and sink. Preserve
`meta.eventId` and `meta.ledgerSequence` so SQLite can validate and deduplicate
the resulting records. Use a dedicated SQLite destination for a new
checkpointed stream.

This example uses two historical Stellar testnet ledger positions. Set
`from` and `through` to a small recent range available on your testnet RPC
endpoint before running it.

```yaml
apiVersion: flowctl/v1
kind: Pipeline
metadata:
  name: testnet-transfers
spec:
  driver: stdio
  delivery:
    stream: stellar:testnet:token-transfer
    from: 6247113
    through: 6247114
    checkpoint:
      path: transfers-checkpoint.db
      revision: transfers-v1
    retry:
      attempts: 2
      replay_safe_sink: true
  sources:
    - id: transfers
      command: ["token-transfer"]
      args: ["--network", "testnet", "--rpc-url", "https://soroban-testnet.stellar.org"]
  processors:
    - id: filter
      command: ["jq", "-c", "select(.transfer != null)"]
  sinks:
    - id: sqlite
      command: ["sqlite-sink"]
      args: ["--db", "transfers.sqlite"]
```

Save it as `testnet-transfers.yaml`, then run
`flowctl validate testnet-transfers.yaml` and
`flowctl run testnet-transfers.yaml`. To continue, raise `through` while
keeping `from`, the revision, and the database paths the same.

## Discover and check processor contracts

For adjacent stdio stages, use `output_event_types` and `input_event_types` to
declare versioned schema IDs. When both sides declare types, every upstream
output type must be explicitly accepted downstream. A missing declaration
means compatibility is unknown, not confirmed. Static checks do not execute
commands and apply to both validation and execution.

To inspect a **trusted** Nebu-compatible executable and check its reported
output schema before starting a run:

```sh
flowctl validate pipeline.yaml --discover source,transform --output json
```

Supply stage IDs from the pipeline. Flowctl runs only those stage executables
with `--describe-json`, without pipeline arguments or environment overrides
and with no inherited environment. This is not a sandbox: only opt in for
executables you trust. Specify the executable directly as the only
`command` element (put normal flags in `args`). Leave generic tools like
jq unselected. Each successful probe contributes its name, version,
role and reported output schema to `data.stages` in JSON mode.
The check uses exact declared IDs, not JSON Schema subsumption or
inspection of runtime records. Existing pipelines without declared types
or explicit discovery are unchanged.

## Bounded delivery receipts (C3.1)

A pipeline can opt in to a single inclusive window of source positions:

```yaml
spec:
  driver: stdio
  delivery:
    stream: stellar:testnet:transfers
    from: 6072262
    through: 6072362
  # sources, processors, and sinks as above. Use receipt-aware endpoints.
```

Each attempt must cover the entire window. The source consumes the supplied
range, then publishes a `source_complete` receipt after it successfully
enumerates and emits the window's data. The sink drains stdin and publishes
`sink_committed` **only after** committing the corresponding data to durable
storage. This includes a completed window with zero output records. Configure
only trusted transforms that consume their entire input and surface their
failures; this protocol does not verify business logic or sink honesty.

Flowctl supplies `FLOWCTL_DELIVERY_STREAM`, `FLOWCTL_DELIVERY_FROM`,
`FLOWCTL_DELIVERY_THROUGH`, and a distinct `FLOWCTL_DELIVERY_RECEIPT` path to
each endpoint. Each writes the following JSON to a temporary sibling file and
atomically renames it onto its receipt path before it exits successfully.
`run_id` and `component_id` come from `FLOWCTL_RUN_ID` and
`FLOWCTL_COMPONENT_ID`. This source example uses the corresponding sink
values and `sink_committed` for a sink receipt.

```json
{"_schema":"flowctl.delivery.v1","kind":"source_complete","run_id":"<run-id>","component_id":"origin","stream":"stellar:testnet:transfers","from":6072262,"through":6072362}
```

After all stages exit zero, Flowctl checks both receipts against the attempt,
component, stream and exact inclusive range. Run the SQLite example with `flowctl run examples/portable/delivery.yaml`.
An absent, stale, partial, or
malformed receipt fails the run. Telemetry, EOF, output row counts and process
exit are not receipts. The receipt files are attempt-local and are not saved
as checkpoints. Receipt-only execution does not resume a run or roll back
sink effects on failure. Re-executing an ambiguous run can repeat committed effects; use a
sink that deduplicates using stable event identities.

### Resume from a local checkpoint (C3.2)

Add a checkpoint to your delivery window:

```yaml
  delivery:
    stream: testnet:fixture
    from: 1
    through: 2
    checkpoint:
      path: portable-checkpoint.db
      revision: fixture-v1
```

Use a dedicated local path (relative to the current working directory or
absolute), distinct from the embedded control-plane database. Create the
parent directory first. The store belongs to one pipeline name, namespace,
stream, initial position, and revision. Treat the revision as a contract
identifier: change it and use a new checkpoint file when changing the source,
storage destination, or transformation in a way that changes replay semantics.
Do not use `--no-persistence` with this mode.

To extend a run, leave `from` and the checkpoint identity unchanged and increase
`through`. With a committed checkpoint through 2, requesting through 6 starts
the next invocation at 3. Asking for an already covered window launches no
stages. Flowctl holds an exclusive local checkpoint lock across the run and
commits the new position only after it verifies both C3.1 receipts. Missing
receipts cannot advance it.

The checkpoint and sink are separate stores. If Flowctl stops after a sink
commit but before writing the checkpoint, the next invocation replays the
uncheckpointed range. Use a replay-safe sink; the example deduplicates
by stream and position. Recovery is from process interruption with the same
local store, not from loss of that disk. Automatic retries require the separate opt-in below.

### Opt in to bounded retries (C3.3)

With the checkpoint above and a **replay-safe sink**, opt in under
`spec.delivery`:

```yaml
    retry:
      attempts: 3
      replay_safe_sink: true
```

Attempts are capped at five and the default is one. A nonzero child exit or an
unconfirmed receipt may retry the uncheckpointed window with a short,
cancellation-aware delay. Setup, checkpoint/storage errors and cancellation
do not retry. Flowctl holds the checkpoint lock across attempts. The same
logical run ID remains on telemetry; each attempt has separate receipt paths
and a distinct `FLOWCTL_DELIVERY_RUN_ID`. Receipt-aware endpoints should use
that value for their receipt's `run_id` (it equals `FLOWCTL_RUN_ID` on
single-attempt runs). Stages should not leave detached work running after exit.

A retry may redo work even if the previous sink commit was durable. Flowctl
does not provide generic exactly-once effects. Interruption tests run a real
CLI and SQLite sink and verify replay after a hard kill on either side of
the sink commit; a portable-runner subprocess test verifies reopen and no
stage launch after a hard kill immediately after checkpoint commit.
