---
layout: docs
title: When to use flowctl and Nebu
description: Compare flowctl, Nebu, and the Stellar Ingest SDK, and learn how their component contracts fit together.
---

# When to use flowctl and nebu

flowctl and nebu solve different parts of working with Stellar data. Nebu makes
data easy to inspect and compose from the command line. Flowctl runs a declared
pipeline as a managed local process group and gives operators a control plane
for component health and run state.

## Choose the smaller tool for the job

| If you want to… | Start with… | Because… |
|---|---|---|
| Inspect a ledger range or try a filter | nebu | Run a processor directly and pipe its JSONL output to `jq`, DuckDB, or your own program. |
| Iterate on event extraction or a custom processor | nebu | The standalone processor contract keeps experimentation close to ordinary CLI development. |
| Run a reusable source → processor → sink pipeline | flowctl | Put component versions, configuration, and connections in a `flowctl/v1` file. |
| See which components registered, check health, inspect a run, or stop it | flowctl | The control plane tracks those pipeline and component lifecycle details. |

You do not need flowctl for every one-off query. Use it when the pipeline
definition and its operation are part of the work you want to repeat.

## Where the Stellar Ingest SDK fits

The [Stellar Ingest SDK](https://developers.stellar.org/docs/data/indexers/build-your-own/ingest-sdk/developer_guide)
provides Go packages for acquiring and interpreting ledger data. It is a good
fit when you want custom indexing behavior inside your own application. That
application still owns how it wires stages, stores results, and handles its
own lifecycle.

| Tool | Main job | Choose it when… |
|---|---|---|
| Stellar Ingest SDK | Go libraries for ledger access and parsing | You want to implement a custom indexer in your application. |
| nebu | Standalone processors and shell composition | You want to inspect data, prototype a transformation, or write JSONL to another tool. |
| flowctl | Component configuration, launch, and run visibility | You want compatible components defined and operated together as a pipeline. |

Flowctl does not replace the SDK. A flowctl source or processor can use Stellar
SDK code internally; flowctl manages the component pipeline around it.

## Example: explore contract events, then run a pipeline

First, use nebu to inspect the latest 100 testnet ledgers:

```bash
nebu install contract-events
nebu fetch --last 100 --network testnet \
  --rpc-url https://soroban-testnet.stellar.org \
  | contract-events > contract-events.jsonl
```

The JSONL file is useful for inspecting records, filtering them with `jq`, or
loading them into a local analysis tool. This is a direct command pipeline; you
manage its range and reruns yourself.

When you want a continuously running source, generate a flowctl starter and run
it:

```bash
flowctl init --preset testnet-duckdb
flowctl validate stellar-pipeline.yaml
flowctl run stellar-pipeline.yaml
```

In another terminal, inspect the active run:

```bash
flowctl status
flowctl pipelines active
```

After stopping the run, query the local DuckDB output:

```bash
duckdb stellar-pipeline.duckdb \
  "SELECT event_type, COUNT(*) FROM contract_events GROUP BY event_type"
```

This compares the same domain task, not byte-for-byte identical output. Nebu
processors write JSONL to standard output; the flowctl components in this
starter exchange typed events over gRPC and the sink writes its own table
schema. A processor may need an adapter to run under both systems, so moving a
nebu command pipeline to flowctl is not necessarily a configuration-only
change.

For a practical mapping of Nebu examples to flowctl components and a guide to
building an SDK-backed processor, see the
[Stellar indexer guide](https://flowctl.withobsrvr.com/building-indexers-with-stellar-sdk.html).

## What flowctl provides today

For its primary `process` runtime, flowctl:

- resolves component references and launches the components as local processes;
- wires source-to-sink delivery, or a sequential processor chain ending in one
  or more sinks;
- tracks component registration, health heartbeats, pipeline run state, and
  failure context through an embedded or external control plane;
- supports operator stop and records run history when persistence is enabled.

The current process runtime is not an arbitrary DAG engine: it does not support
general fan-in or arbitrary topologies. Flowctl is not a scheduler or a
high-availability service. It does not automatically restart failed runs or
own source checkpoints. A delivery error fails the run; operators decide
whether and where to resume, with replay behavior determined by the source
configuration and downstream sink.

Nebu remains independently useful without flowctl. Its [flowctl integration
contract](https://github.com/withObsrvr/nebu/blob/main/docs/FLOWCTL_INTEGRATION.md)
describes status and process signals for an orchestrator integration. Flowctl's
current runtime does not directly consume Nebu's status file, and this contract
does not make every Nebu processor automatically compatible with flowctl's
gRPC component contract.

## In short

- **Explore and compose data:** use nebu.
- **Define, launch, and inspect a component pipeline:** use flowctl.
- **Use both:** prove the event shape with nebu, then build or select a flowctl
  component adapter when you need the flowctl run and health view.

See the [flowctl quick start](https://flowctl.withobsrvr.com/quickstart.html),
[starter indexer guide](https://flowctl.withobsrvr.com/indexers.html), and
[processor-building guide](https://flowctl.withobsrvr.com/BUILDING_PROCESSORS.html).
