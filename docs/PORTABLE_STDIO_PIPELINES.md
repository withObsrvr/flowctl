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

## Limitations (not a full C2 implementation)

- The embedded control plane tracks the **overall pipeline run**, but individual stdio child processes do not yet register gRPC component health, send heartbeat metrics, or publish stage-level persistent status. The control plane is gRPC; **data processors themselves are not**.
- No automatic restart or source checkpoint ownership; a successful process exit is **not** a durable sink acknowledgment.
- OCI image-based execution and distributed placement are not supported in this mode.
- No fan-out/fan-in or arbitrary DAG, no multiple sources or sinks.
- Flowctl does **not** yet call `--describe-json` or enforce input/output schema compatibility for these commands. Provide trusted, pinned executable paths and test their outputs.
- The driver connects raw byte streams. It is the processor author's responsibility to ensure each input/output boundary uses a compatible format. For NDJSON filters, do not feed raw Stellar ledger XDR directly into jq.
- This path is primarily intended for Unix-like hosts. Portable OS cancellation semantics require additional testing.

## Implementation roadmap to full C2

1. Add a no-side-effect `--describe-json` preflight and schema/transport negotiation.
2. Ingest each stage's `nebu.status.v1` status stream and publish per-stage status and throughput in the already-persisted pipeline run.
3. Extend flowctl's control-plane inspect/stop behavior with per-stage process details and verify cross-process cancellation.
4. Implement a gRPC bridge as an **optional adapter**, preserving provenance and many-to-one/one-to-many cardinality.
5. Add checkpoint commits and restart around the opt-in bounded delivery protocol below.

**Design choice:** portable processes are the default low-friction substrate; a gRPC adapter is for interoperability with existing gRPC pipelines, not a requirement imposed on jq or Python programs.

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
as checkpoints. C3.1 neither resumes a run nor rolls back sink effects on
failure. Re-executing an ambiguous run can repeat committed effects; use a
sink that deduplicates using stable event identities.
