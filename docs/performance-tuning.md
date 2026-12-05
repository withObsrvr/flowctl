# Measuring pipeline performance

Flowctl has no published throughput, latency, or resource-use guarantees. The
result depends on the source backend, component versions, event size, sink,
network, and host. Measure the exact pipeline you plan to operate.

## Supported process topology

The primary process runtime supports direct source-to-sink delivery or a
sequential processor chain with fan-out to sinks. General fan-in, arbitrary
DAGs, and buffered sink queues are not supported. See the [configuration
guide](configuration.md#configuration-format) for the current boundary.

## A repeatable measurement

For a useful comparison, keep these inputs fixed between runs:

- source backend, network, and ledger range;
- source, processor, and sink versions;
- pipeline configuration and host;
- database state and indexes.

Use a bounded ledger range where the source supports it, then inspect the
destination directly to confirm the data was committed. Do not treat the
current `events_processed` run field as a durable-write or throughput metric.

For runtime diagnosis, run with debug logging and inspect the component logs:

```bash
flowctl run pipeline.yaml --log-level=debug
```

Flowctl currently provides component registration, health heartbeats, run
state, and delivery errors. It does not expose a built-in Prometheus metrics
endpoint or provide autoscaling. Use metrics and profiling provided by the
individual components or their database, and benchmark those components in
the same configuration used by the pipeline.
