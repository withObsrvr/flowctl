# ADR 0004: Opt-in bounded delivery receipts for stdio

**Status:** Proposed  
**Date:** 2026-12-13

## Context

Portable subprocess exit and Nebu telemetry are not durable delivery
evidence. Filters can consume an entire source window and emit no rows.
A checkpoint based on the last observed record could be wrong in either
direction. Flowctl's existing gRPC and ordinary stdio contracts stay intact.

## Decision

Start with one explicitly configured, inclusive, ordered source window per
run. Give its source and sink separate terminal receipt paths. A conforming
source attests enumeration through the configured end; a conforming sink
attests its durable commit for the whole successfully drained window.
Flowctl checks both receipts, exact run/component/stream/range identities,
and all stage exit codes. Data remains in the existing OS pipes. Status
continues on a separate channel. A zero-output window can be confirmed.

The first version is scoped to trusted, deterministic local stdio stages.
It does not infer coverage from rows; it requires conforming endpoints and
full-input transforms. It introduces no checkpoint write or retry logic.
C3.2 may persist the last confirmed window before scheduling another attempt;
C3.3 tests interruption and replay. Neither can claim generic exactly-once.

## Consequences

- A zero exit with missing or incompatible receipts fails only in opt-in mode.
- An ambiguous failure can leave committed sink effects; use a sink with
  stable deduplication or replay-safe writes.
- Ordinary stdio and gRPC still make no durable delivery guarantee.
