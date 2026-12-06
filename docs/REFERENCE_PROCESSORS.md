# Processor examples and status

This page distinguishes runnable processor artifacts in this repository from
ideas for future examples. The component metadata files and pipeline YAML are the
source of truth for versions, event types, ports, and configuration.

## Runnable in this repository

| Component | Role | Input → output | Metadata and example |
|---|---|---|---|
| `contract-events-processor` | Extract Soroban contract events from ledgers | `stellar.ledger.v1` → `stellar.contract.events.v1` | [`metadata.json`](../docker/contract-events-processor/metadata.json), [`testnet-duckdb-pipeline.yaml`](../examples/quickstart/testnet-duckdb-pipeline.yaml) |

The example pipeline is the maintained end-to-end reference. It uses a Stellar
source and DuckDB sink; inspect its YAML and the linked metadata for the current
configuration. The processor binary is an external component artifact, not code
implemented in this repository.

## Component development path

For a new processor, start with the gRPC component contracts in [`proto/`](../proto),
the SDK guidance in [`BUILDING_PROCESSORS.md`](BUILDING_PROCESSORS.md), and the
[Stellar SDK indexer guide](building-indexers-with-stellar-sdk.md). A Nebu prototype
can help validate transformation logic, but a Nebu component is not automatically a
flowctl component: it must implement the flowctl component contract and be included in
a compatible pipeline.

## Ideas, not shipped components

These are candidate examples only; this repository does not currently provide their
component metadata or runnable pipeline examples:

- token-transfer extractor (`stellar.ledger.v1` → `stellar.token.transfer.v1`)
- contract-event filter (same input and output event type)
- contract-invocation extractor
- amount filter and deduplication transform

Promote an idea to the runnable list only after a versioned component artifact,
metadata, tests, and a checked-in pipeline example exist. Avoid maintaining a second
catalog of field-level contracts here; link to the component metadata instead.
