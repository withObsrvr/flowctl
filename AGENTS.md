# Agent notes

Treat code, schemas, CI checks, and tests as authoritative. Do not restate their
behavior here; inspect them when a task depends on current behavior.

Before changing a public contract, architecture, or security posture, check
[`docs/engineering-profile.md`](docs/engineering-profile.md) and the accepted
ADRs. Record a new decision in `docs/adr/` when the change requires one.

Keep flowctl usable without a hosted OBSRVR service. Never make pubnet an
implicit network choice. Do not rename the protobuf package or add control-plane
authentication ad hoc; both require coordinated design.

For lifecycle changes, review process and container orchestration behavior and
cover both when both paths implement the behavior. Run the narrowest relevant
checks, plus the required CI checks before proposing a merge.
