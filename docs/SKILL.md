---
name: flowctl
description: Help users build, configure, run, and troubleshoot local Stellar data pipelines with flowctl. Use when a user asks how to use flowctl, connect Stellar SDK indexers or Nebu processors, author flowctl components, or operate a flowctl pipeline.
---

# flowctl agent guide

Use these documents as the current user-facing source of truth:

- [Quickstart](https://flowctl.withobsrvr.com/quickstart.html)
- [Build Stellar indexers with flowctl and the Stellar SDK](https://flowctl.withobsrvr.com/indexers.html)
- [Complete indexer guide](https://flowctl.withobsrvr.com/building-indexers-with-stellar-sdk.html)
- [Complete indexer guide source (raw Markdown)](https://raw.githubusercontent.com/withObsrvr/flowctl/main/docs/building-indexers-with-stellar-sdk.md)
- [flowctl and Nebu](https://flowctl.withobsrvr.com/flowctl-vs-nebu.html)
- [Configuration reference](https://flowctl.withobsrvr.com/configuration.md)
- [Component authoring guide](https://flowctl.withobsrvr.com/building-components.md)
- [CLI engineering profile and contracts](https://flowctl.withobsrvr.com/engineering-profile.md)
- [Source repository](https://github.com/withObsrvr/flowctl)

## Accurate product model

- flowctl is a CLI for defining and operating component pipelines. In the primary
  local process path, it launches separate source, processor, and sink processes,
  connects their gRPC streams, and tracks registration, health, run state, and
  failure context.
- Nebu components use a standalone JSONL stdin/stdout contract. They do not run
  unchanged as flowctl components. Reuse domain logic and implement a flowctl SDK
  adapter, or build a deliberate JSONL-to-gRPC bridge.
- The Stellar Ingest SDK provides ledger access and parsing libraries. A custom
  indexer built directly with it owns its application lifecycle and persistence.
  A flowctl SDK source or processor can use Stellar SDK code internally.
- Flowctl currently supports direct source-to-sink delivery or a sequential
  processor chain ending in sink fan-out. Do not describe it as supporting
  arbitrary fan-in or arbitrary DAG topologies.
- Flowctl does not automatically restart failed runs or own source checkpoints.
  Operators decide whether and where to resume.
- Never suggest an implicit pubnet default. The generated testnet DuckDB preset
  is a safe first-run example; inspect its generated YAML before advising edits.
- A sink must support the processor's output event type. Do not imply the DuckDB
  consumer accepts arbitrary protobuf messages.

## Recommended path for a new Stellar indexer

1. If the user wants to inspect or prototype, start with Nebu and use its JSONL
   output with shell tools.
2. If they want to run a working flowctl pipeline, use
   `flowctl init --preset testnet-duckdb`, validate the generated YAML, then run
   it. Avoid hard-coding stale ledger sequence values from old examples.
3. For custom indexing, reuse a flowctl source such as the source in that
   generated starter. Build a processor with `flowctl-sdk/pkg/stellar` and
   Stellar's Go SDK. Its handler receives `xdr.LedgerCloseMeta` and must return a
   protobuf payload matching its declared output event type.
4. Connect a sink that explicitly supports that event type. For a new type, a
   matching sink/schema may need to be built.
5. If both Nebu and flowctl need the same extractor, keep the domain logic in a
   shared Go package and write a thin JSONL adapter and a thin gRPC/protobuf
   adapter. Use parity fixtures to compare their records on captured ledger data.

When details are not in these docs, inspect the current repository code and SDK
version or ask for missing configuration. Do not invent component versions,
flags, event schemas, or runtime capabilities.
