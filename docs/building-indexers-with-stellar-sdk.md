---
layout: docs
title: Build a Stellar indexer with the SDK and run it with flowctl
description: Map Nebu examples to flowctl and build Stellar SDK-backed indexers with compatible pipeline components.
---

# Build a Stellar indexer with the SDK and run it with flowctl

The Stellar Ingest SDK and flowctl solve different parts of an indexer:

- **Stellar SDK** reads and interprets ledger data in Go.
- **flowctl** starts compatible source, processor, and sink components, connects
  them, and exposes their health and run state.
- **Nebu** is useful for exploring data and composing standalone JSONL commands.

## Choose a pipeline runtime

| If you want to… | Start here |
|---|---|
| Run standalone Nebu commands and filters such as jq under Flowctl | Use a linear [portable stdio pipeline](PORTABLE_STDIO_PIPELINES.html). Keep the existing executables and check that adjacent stages agree on format. |
| Run the contract-events DuckDB starter or build a processor that exchanges protobuf events | Use the [gRPC starter](#run-the-existing-contract-events-indexer) and the Flowctl SDK. Match each processor's declared output type to the sink's supported input. |

### Run a Nebu pipeline over stdio

Start with [the bounded testnet example](PORTABLE_STDIO_PIPELINES.html#run-nebu-with-checkpointed-sqlite).
It runs `token-transfer → jq → sqlite-sink` under Flowctl. The origin turns
ledger data into NDJSON for jq, and the sink stores the filtered records.
Select `spec.driver: stdio` in the pipeline YAML.

For a backfill you want to resume, use the example's bounded delivery
configuration. Use a receipt-aware build of `token-transfer` linked against
Nebu v0.8.1 or later and SQLite sink v0.1.1 or later. Preserve the event ID
and ledger sequence through filters. Flowctl advances the checkpoint after
both endpoints confirm the window. If a retry replays already committed
events, the sink deduplicates them by event ID.

### Map Nebu examples to gRPC components

If you choose gRPC, use compatible Flowctl components or adapt the extraction
logic behind the SDK. The table maps common shell stages to their gRPC
counterparts.

| Nebu example | flowctl path | What must match |
|---|---|---|
| `nebu fetch ... \| contract-events` | `raw-ledger-source` → `contract-events-processor` → a compatible sink | The existing processor emits `stellar.contract.events.v1`; the sink must accept that type. |
| `token-transfer` or another ledger extractor | `raw-ledger-source` → your SDK-backed processor → a compatible sink | Your processor must emit a declared protobuf event type, and the sink must consume it. |
| `usdc-filter`, `amount-filter`, or `jq` | Add the predicate to your extractor, or implement a flowctl processor | For separate stages, use the currently supported sequential processor chain. |
| `json-file-sink`, `nats-sink`, or another Nebu sink | Use or build a flowctl sink | A Nebu JSONL sink does not implement flowctl's gRPC consumer interface. |

The existing `contract-events-processor` is the starting point for the gRPC example below. The other examples need a flowctl-compatible adapter and, for new
event types, a sink that knows that schema. Flowctl's process runtime currently
supports a source-to-sink path or a sequential processor chain ending in one or
more sinks; it is not a general fan-in DAG engine.

## Run the existing contract-events indexer

Install flowctl and generate the current testnet starter. The starter pins
compatible components and chooses its initial ledger using the current init
implementation, so use the generated YAML rather than copying a historical
ledger number from an old example:

```bash
flowctl init --preset testnet-duckdb
flowctl validate stellar-pipeline.yaml
flowctl run stellar-pipeline.yaml
```

In another terminal, inspect the run:

```bash
flowctl status
flowctl pipelines active
```

This runs the existing flowctl component that extracts contract events and the
DuckDB sink configured for that event type. It is the best first check that
source acquisition, SDK decoding, gRPC delivery, and storage work together.
It is a running pipeline, not a hosted service or a guarantee of automatic
restart/checkpoint recovery.

## Build a custom SDK-backed processor

For a custom indexer, start from the [flowctl SDK quickstart](https://github.com/withObsrvr/flowctl-sdk/blob/main/docs/QUICKSTART.md)
and the [contract-events processor example](https://github.com/withObsrvr/flowctl-sdk/tree/main/examples/contract-events-processor).
That example uses the SDK's `stellar.Run` wrapper: flowctl supplies each
`stellar.ledger.v1` event, the wrapper decodes it to
`xdr.LedgerCloseMeta`, and your callback runs the indexing logic.

The core shape is:

```go
stellar.Run(stellar.ProcessorConfig{
    ProcessorName: "My Indexer",
    OutputType:    "my.indexer.events.v1",
    ProcessLedger: func(passphrase string, ledger xdr.LedgerCloseMeta) (proto.Message, error) {
        // Use Stellar SDK ingest readers/processors to inspect transactions,
        // operations, or contract events from this ledger.
        // Convert the result to the protobuf message named by OutputType.
        return buildMyEventBatch(passphrase, ledger)
    },
})
```

This is a shape, not a complete buildable program: `buildMyEventBatch` and
`my.indexer.events.v1` must be implemented by your project. The callback's
protobuf message and `OutputType` must describe the same event contract. For
example, the SDK's contract-events sample uses the existing
`contract_events` processor and returns its `stellar.contract.events.v1` batch.

The SDK includes Stellar's Go SDK and provides
`ingest.NewLedgerTransactionReaderFromLedgerCloseMeta` for reading transactions
from a ledger close meta. For extraction logic, see the SDK's
[`EventsFromLedger` implementation](https://github.com/withObsrvr/flowctl-sdk/blob/main/pkg/stellar/processors/contract_events/contract_events.go)
and the official [Stellar Ingest SDK guide](https://developers.stellar.org/docs/data/indexers/build-your-own/ingest-sdk/developer_guide).
If you instead build a standalone indexer directly with Stellar's Ingest SDK,
you also own ledger backend selection, iteration, persistence, retries, and
process lifecycle. Flowctl can manage that application only after it implements
the flowctl source or processor gRPC contract.

### Build and connect it

Build the component in its Go module. For the SDK's example repository, the
command is:

```bash
git clone https://github.com/withObsrvr/flowctl-sdk.git
cd flowctl-sdk/examples/contract-events-processor
go build -o ./bin/contract-events-processor .
```

For your own processor, build its main package instead and use the resulting
absolute binary path in the pipeline's `command`. Keep the generated source
configuration, and replace the processor's pinned `type` with a local command.
For example, if you used the contract-events protobuf output, keep a sink that
accepts `stellar.contract.events.v1`:

```yaml
processors:
  - id: contract-events
    command: ["/absolute/path/to/bin/contract-events-processor"]
    inputs: ["stellar-source"]
    env:
      COMPONENT_ID: contract-events
      NETWORK_PASSPHRASE: "Test SDF Network ; September 2015"
      PORT: ":50054"
      ENABLE_FLOWCTL: "true"
```

The SDK wrapper reads configuration from environment variables (and optionally
`processor.yaml`). Flowctl injects `ENABLE_FLOWCTL=true`, the component ID, and
the active control-plane endpoint when launching a local process. Set the
network passphrase and a unique component `PORT` in the pipeline environment.
Check the SDK version's configuration guide when changing the wrapper or its
defaults.

Then validate and run the edited pipeline:

```bash
flowctl validate stellar-pipeline.yaml
flowctl run stellar-pipeline.yaml
```

If you change `OutputType`, also change the emitted protobuf message and connect
a sink that declares the matching input event type. Do not assume the DuckDB
consumer accepts arbitrary protobuf events; its supported schema is determined
by that component's implementation.

## Keep NeBu and flowctl implementations aligned

When one extraction should run in both tools, put the domain logic in a shared
Go package that accepts ledger data and returns typed domain records. Keep the
tool-specific code thin:

```text
shared Stellar SDK extraction package
  ├── Nebu adapter: JSONL input/output contract
  └── flowctl adapter: gRPC + protobuf event contract
```

This reuses the indexing logic without pretending the runtime contracts are
interchangeable. If the two adapters serialize the same logical event, add
parity fixtures so a captured ledger produces equivalent records from each.

For source customization, first try the published `raw-ledger-source` in the
generated flowctl starter. Implement a custom flowctl source with
`flowctl-sdk/pkg/source` only if you need a different ledger backend or source
behavior. That source must serialize ledger close metadata into the shared
`stellar.ledger.v1` event contract and provide the SDK's gRPC source interface.

## Further reading

- [Nebu examples and processor model](https://nebu.withobsrvr.com/)
- [Build processors for flowctl](https://flowctl.withobsrvr.com/BUILDING_PROCESSORS.html)
- [Build flowctl components](https://flowctl.withobsrvr.com/building-components.html)
- [Flowctl and Nebu: where each fits](https://flowctl.withobsrvr.com/flowctl-vs-nebu.html)
- [Stellar Ingest SDK architecture](https://developers.stellar.org/docs/data/indexers/build-your-own/ingest-sdk/developer_guide/architecture)
- [Stellar SDK transaction statistics example](https://developers.stellar.org/docs/data/indexers/build-your-own/ingest-sdk/examples/transaction_statistics)
