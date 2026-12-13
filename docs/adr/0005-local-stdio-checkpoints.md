# ADR 0005: Dedicated local stdio delivery checkpoint

**Status:** Proposed  
**Date:** 2026-12-13

C3.1 receipts establish a bounded attempt's coverage and commit evidence.
They are ephemeral and not sufficient to restart from a known position.

Opt-in checkpointing uses a dedicated versioned local Bolt database.
Its record belongs to one namespace/name, stream, initial position and
operator revision, and stores the last committed position and run ID.
The caller extends the through position but cannot rewrite the initial
position. The same file serializes attempts using Bolt's exclusive lock.
The data pipeline and the regular run history retain their separate roles.

Only verified receipts for a complete contiguous attempt can move the
checkpoint forward. When the requested end is already covered, no stages
execute. A stored position is updated before returning success. Sink
and checkpoint commits are not atomic together; interruption between them
causes replay. The sink must provide replay-safe effects if duplicates
are unacceptable. No automatic retry, cross-host locking, or disaster
recovery guarantee is introduced here.
