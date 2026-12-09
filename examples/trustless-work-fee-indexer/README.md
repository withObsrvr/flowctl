# Trustless Work fee indexer

This example builds a local, replayable index over successful Stellar Asset
Contract transfers into the Trustless Work fee account. It stores the transfer
facts in DuckDB and exposes daily, cumulative, and per-asset SQL views that
mirror the supplied Dune query logic.

## What it indexes

The processor reads `stellar.ledger.v1`, decodes ledger close metadata, and
keeps successful SAC `transfer` events whose recipient is `FEE_ACCOUNT` and
whose amount is positive. It stores the ledger timestamp, transaction hash,
operation/event position, sender, recipient, asset, amount, and SAC contract
ID. A stable transfer ID makes a replay idempotent.

The volume columns divide fees by `0.003`, matching the provided SQL. This is
an estimate that assumes a 0.3% fee rate; it is not an independently observed
released-volume measure.

## Build and run a bounded archive backfill

Requires Go matching the repository's toolchain, `flowctl` on `PATH`, and
network access to the public Stellar archive bucket.

```sh
cd examples/trustless-work-fee-indexer
./scripts/run-archive-backfill.sh START_LEDGER END_LEDGER
```

Replace the ledger arguments with the inclusive range to index. The script
builds the processor and sink, renders a pipeline file, validates it with
flowctl, and runs it. The source uses `raw-ledger-source@0.2.7` with the public
archive configuration. Components run as local processes. The script uses an
ephemeral control-plane port and in-memory service registry; indexed rows remain
durable in DuckDB.

The processor logs a progress message every 1,000 ledgers and logs each ledger
that contains matching fee transfers. The raw source itself logs stream start,
failure, and completion, rather than every ledger.

The generated file is `pipeline.archive.generated.yaml`. The database defaults
to `trustless-work-fees.duckdb` in this directory. Set `DUCKDB_PATH` in the
pipeline before running if you want another path. Set `FEE_ACCOUNT` in the
processor configuration if indexing another account; the supplied pipeline
defaults to the Trustless Work account from the Dune SQL. The sink stores the
rows emitted by the processor and has no separate fee-account setting.

## Query the indexed data

```sql
SELECT * FROM trustless_work_daily_fee_revenue_180d ORDER BY day;
SELECT * FROM trustless_work_cumulative_fee_revenue_360d ORDER BY day;
SELECT * FROM trustless_work_revenue_by_asset_360d ORDER BY total_fee_amount DESC;
```

The raw rows are in `trustless_work_fee_transfers`. Window limits move with
DuckDB's `current_date`, like the supplied Dune queries. Compare results only
after selecting the same network, ledger/time range, and evaluation date.

## Scope and validation

This is a local indexing path, not a hosted API or a finished always-on
service. The example covers historical ranges from a public archive. It does
not yet resolve a date to ledger sequence, automatically hand off from archive
backfill to live RPC, or persist a coordinated source checkpoint. To validate
parity with Dune, run an overlapping range and compare transfer rows and
aggregates at the same cutoff; the screenshot alone does not provide enough
row-level data to establish parity.
