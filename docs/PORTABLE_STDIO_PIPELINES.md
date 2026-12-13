# Portable stdio pipelines (experimental)

Flowctl can execute a nebu-compatible pipeline without gRPC component servers by using `spec.driver: stdio`.

This is an **opt-in experimental process driver**. The existing gRPC pipeline remains the default. This driver is designed for trusted, installed command-line processors with a portable stream interface.

## Example

```yaml
apiVersion: flowctl/v1
kind: Pipeline
metadata:
  name: portable-transfer-demo
spec:
  driver: stdio
  sources:
    - id: fixture
      command: ["cat", "examples/portable/transfers.ndjson"]
  processors:
    - id: usdc
      command: ["jq", "-c", "select(.asset == \"USDC\")"]
  sinks:
    - id: save
      command: ["tee", "portable-output.ndjson"]
```

Run:

```sh
flowctl validate examples/portable/pipeline.yaml
flowctl run examples/portable/pipeline.yaml
```

The source and transforms write records on stdout; the sink consumes stdin. In this example, `tee` writes the result to disk and its own stdout is discarded by the runner. Each stage's stderr remains visible for diagnostics.

## Execution guarantees

- Exactly **one source**, **zero or more processors**, and **one sink** in a **linear chain**.
- Commands are executed **directly**, not through an implicit shell; explicit shell commands are possible but must be trusted and reviewed.
- Stage processes run concurrently and use kernel pipes for bounded backpressure. Sink stages launch before upstream sources.
- A shared run identifier is provided through `FLOWCTL_RUN_ID`/`NEBU_RUN_ID`; component IDs through `FLOWCTL_COMPONENT_ID`/`NEBU_COMPONENT_ID`.
- All components must exit zero for the pipeline to succeed. Any nonzero exit cancels the other stages.
- SIGINT cancellation is propagated to subprocesses, with forced termination after a short grace period.

## Limitations (not a full C2 implementation)

- No gRPC control-plane registration, health endpoint, or `flowctl status` run history for stdio stages yet.
- No automatic restart or source checkpoint ownership; a successful process exit is **not** a durable sink acknowledgment.
- OCI image-based execution and distributed placement are not supported in this mode.
- No fan-out/fan-in or arbitrary DAG, no multiple sources or sinks.
- Flowctl does **not** yet call `--describe-json` or enforce input/output schema compatibility for these commands. Provide trusted, pinned executable paths and test their outputs.
- The driver connects raw byte streams. It is the processor author's responsibility to ensure each input/output boundary uses a compatible format. For NDJSON filters, do not feed raw Stellar ledger XDR directly into jq.
- This path is primarily intended for Unix-like hosts. Portable OS cancellation semantics require additional testing.

## Implementation roadmap to full C2

1. Add a no-side-effect `--describe-json` preflight and schema/transport negotiation.
2. Persist run and per-stage status and ingest each stage's `nebu.status.v1` status stream.
3. Hook start/stop/inspect into flowctl's control-plane lifecycle.
4. Implement a gRPC bridge as an **optional adapter**, preserving provenance and many-to-one/one-to-many cardinality.
5. Add durability as a separate C3 protocol, requiring sink acknowledgments and explicit source checkpoint commits.

**Design choice:** portable processes are the default low-friction substrate; a gRPC adapter is for interoperability with existing gRPC pipelines, not a requirement imposed on jq or Python programs.
