# C2.2 — Portable processor observability

The `stdio` driver observes each process without changing its stdin/stdout contract.
A generic executable needs no additional work to report its start, PID and exit
status. A nebu processor can additionally emit `nebu.status.v1` to a
`NEBU_STATUS_FILE` assigned by flowctl.

## Two independent signals

1. **Process state** is observed by the parent: starting, running, succeeded,
   or failed. No child process can declare itself healthy after it has exited
   with a nonzero status.
2. **Reported progress** comes from validated `nebu.status.v1` records. This
   includes `working`, `blocked`, `done`, `idle`, `error`, ledger
   progress and `events_processed`. When no structured status is emitted,
   process supervision still works, and event counts are not guessed.

The per-run component registration is published through flowctl's existing
`flowctl.v1.ControlPlaneService`; **data processing remains direct OS pipes**.
The control plane does not require each component to run a gRPC server.

## Operator view

While the embedded control plane is running:

```shell
flowctl status --control-plane-port 8080 --include-unhealthy
flowctl status --control-plane-port 8080 --output json
flowctl pipelines run-info <run-id> --control-plane-port 8080
```

The status view lists components with their role, process status, PID,
reported nebu state and available counters. If at least two increasing
`events_processed` samples arrive, flowctl computes the observed per-stage
events/second rate; a single sample never produces an invented rate. `pipelines run-info` presents
per-stage reported record counters using the existing protobuf
`RunMetrics.component_metrics` map. Numeric fields are not inferred from
raw pipe throughput: nebu's `events_processed` describes consumed records,
not necessarily records emitted after a filter.

## Safety and compatibility

- Status is never read from data stdout or free-form stderr.
- The supervising process provides a run-scoped status path in
  `NEBU_STATUS_FILE` and identifies the stage through
  `FLOWCTL_COMPONENT_ID`.
- The reader accepts only complete bounded NDJSON records of schema
  `nebu.status.v1`, with matching run/component identity and consistent
  state/lifecycle values.
- The status message string and any other unrecognized fields are dropped,
  preventing arbitrary input data or secrets from being persisted.
- Missing status output is normal for jq/Python programs which do not opt
  into the nebu status protocol.
- The parent keeps component heartbeats active even if a processor is idle.
- No new `.proto` service is required. The existing gRPC runtime is unchanged.

## Limits

This milestone provides **run-scoped component health and counters**, not
automatic restarts, checkpoint ownership, durable sink acknowledgment, or
mixed-protocol pipeline execution. `flowctl status` connects to a running
control plane. The run-info counters are persisted through its existing
storage mechanism, but post-exit inspection still requires an accessible
control plane exposing that data. No byte/second rates are fabricated.

Future work (C2.3) adds `--describe-json` verification, typed interface
compatibility checks and conformance fixtures. C3 adds durability.
