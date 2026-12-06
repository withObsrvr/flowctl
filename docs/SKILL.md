---
name: flowctl
description: Find current flowctl guidance for Stellar pipelines, SDK-backed components, and operations.
---

# flowctl agent guide

Use these sources before recommending commands or component versions:

- [Quickstart](https://flowctl.withobsrvr.com/quickstart.html)
- [Build Stellar indexers](https://flowctl.withobsrvr.com/indexers.html)
- [Full indexer guide](https://flowctl.withobsrvr.com/building-indexers-with-stellar-sdk.html)
- [flowctl and Nebu](https://flowctl.withobsrvr.com/flowctl-vs-nebu.html)
- [Configuration](https://flowctl.withobsrvr.com/configuration.html)
- [Component authoring](https://flowctl.withobsrvr.com/building-components.html)
- [CLI contracts](https://flowctl.withobsrvr.com/engineering-profile.html)
- [Raw indexer-guide Markdown](https://raw.githubusercontent.com/withObsrvr/flowctl/main/docs/building-indexers-with-stellar-sdk.md)
- [Repository](https://github.com/withObsrvr/flowctl)

## Boundaries to preserve

- A Nebu JSONL executable is not a flowctl gRPC component. Reuse its logic with
  a flowctl SDK adapter or provide an explicit bridge.
- The process runtime supports a source-to-sink path or sequential processors
  with sink fan-out; do not claim general fan-in or arbitrary DAG support.
- Flowctl does not automatically restart failed runs or own source checkpoints.
- A sink must support its upstream event type. Do not assume DuckDB accepts an
  arbitrary protobuf message.
- Keep the network explicit. Use `flowctl init --preset testnet-duckdb` as the
  first-run example and inspect generated YAML before recommending edits.

When docs do not establish a version, flag, or capability, inspect the current
code and schemas or ask for the missing details. Do not guess.
