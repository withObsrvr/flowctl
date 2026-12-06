# Flowctl architecture

This page describes the boundaries between pipeline definitions, the control plane,
the runner, and component processes. Implementation details live in Go types, protobuf,
and CUE; links below point to those sources.

## Supported runtime shape

The primary runtime is local process orchestration. A pipeline is currently a linear
source/processor chain with sink fan-out, or direct source-to-sink delivery. The process
runtime does not support arbitrary DAG fan-in. Container orchestration, Kubernetes,
automatic restart, and high availability are not equivalent supported runtimes.
See [current focus](../README.md#current-focus) and the
[pipeline schema](../schemas/cue/schema.cue).

```text
pipeline YAML ──> validate/resolve ──> launch component processes
                                            │
                                  register + discover endpoints
                                            │
source ──gRPC stream──> processor chain ──gRPC stream──> sink(s)
                                            │
                                     run status / health
                                            │
                                     control plane + store
```

The control plane coordinates registration, endpoint discovery, health, and run history.
After stream setup, events travel directly over component-to-component gRPC streams;
flowctl does not proxy each event or own component checkpoints. A control-plane outage
can prevent startup or reduce observability. The runner's stream lifecycle and failure
handling are implemented in [`internal/runner`](../internal/runner), with stream wiring
in [`stream_orchestrator.go`](../internal/runner/stream_orchestrator.go).

## Source of truth

| Concern | Authoritative implementation |
|---|---|
| CLI grammar and adapters | [`cmd/`](../cmd) |
| Pipeline format and validation | [`schemas/cue/schema.cue`](../schemas/cue/schema.cue), [`internal/config`](../internal/config) |
| Component and control-plane wire contracts | [`proto/`](../proto) |
| Runtime lifecycle and supervision | [`internal/runner`](../internal/runner), [`internal/orchestrator`](../internal/orchestrator) |
| Stream wiring and delivery semantics | [`internal/runner/stream_orchestrator.go`](../internal/runner/stream_orchestrator.go) |
| Run queries and waits | [`internal/application/pipeline_runs.go`](../internal/application/pipeline_runs.go) |
| Persistent run and component state | [`internal/storage`](../internal/storage) |
| Terminal and machine output | [`internal/cliout`](../internal/cliout) |

For behavior that must stay stable, tests and contract definitions are authoritative;
this overview intentionally avoids duplicating their fields, enum values, and transition
tables.

## Design constraints

- A component is a separate source, processor, or sink process implementing the gRPC
  contracts in `proto/`.
- The control plane records operational state; it is not the pipeline event transport.
- Transport receipt, processor completion, sink acknowledgement, and durable sink commit
  are distinct guarantees. A component must document its own checkpoint and commit
  semantics.
- Process and container orchestration have separate maturity. See the current runtime
  tests before relying on container behavior.
- Stellar network selection is explicit configuration; flowctl must not default to
  pubnet.

## Further reading

- [Engineering profile and known gaps](engineering-profile.md)
- [Building processors](BUILDING_PROCESSORS.md)
- [Building indexers with the Stellar SDK](building-indexers-with-stellar-sdk.md)
- [Architecture decisions](adr/)
