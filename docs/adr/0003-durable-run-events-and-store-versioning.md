# ADR 0003: Durable pipeline run events and BoltDB schema versioning

**Status:** Accepted  
**Date:** 2026-12-05

## Context

Pipeline runs are persisted in BoltDB without a recorded file format version.
Operators and clients can read current run state, but cannot resume a lifecycle
history or distinguish state changes without polling. A future UI needs the same
authoritative behavior as the CLI. Emitting events only from process memory would
allow event history to disagree with persisted run state after a crash.

The existing protobuf package is the unversioned `flowctl` package. Renaming it
would break deployed components and is deferred by ADR 0002.

## Decision

1. Record a monotonically increasing, store-wide sequence on each committed run
   lifecycle event. Event records contain the run ID, event type, resulting status,
   UTC occurrence time, and any run error.
2. Append run creation, status changes, and newly recorded errors in the same BoltDB
   transaction that persists the corresponding run record. Metrics-only updates do
   not create lifecycle events.
3. Expose cursor-based event listing through an additive control-plane RPC. Clients
   can poll it to follow events and resume after interruption. No in-memory event
   broker is authoritative.
4. Record the BoltDB format version in a metadata bucket. Opening an unversioned
   store migrates it atomically; existing buckets and records are preserved. A
   per-run sequence index supports bounded event reads without rescanning other
   runs' history. A store with a newer version fails to open rather than being
   silently downgraded.
5. Keep the existing protobuf package and existing wire fields unchanged. New event
   RPCs and messages are additive. CLI machine output identifies event records with
   `flowctl.pipeline_run_event.v1`.

## Consequences

- Run history can be queried and resumed through embedded or remote control planes.
- Every event returned from storage corresponds to a run state commit.
- The journal is limited to lifecycle changes; it is not a data-plane event log.
- The store-wide cursor can have gaps when a client filters by run ID. Consumers
  should treat it as an opaque increasing cursor, not a count of that run's events.
- Run-filtered reads scan only that run's indexed event keys.
- The API package remains unversioned until the coordinated migration described in
  ADR 0002.
