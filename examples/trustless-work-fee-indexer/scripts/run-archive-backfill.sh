#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 2 || ! $1 =~ ^[0-9]+$ || ! $2 =~ ^[0-9]+$ ]]; then
  echo "usage: $0 START_LEDGER END_LEDGER" >&2
  exit 2
fi
if (( $1 < 1 || $2 < $1 )); then
  echo "ledger range must satisfy 1 <= START_LEDGER <= END_LEDGER" >&2
  exit 2
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$SCRIPT_DIR"
mkdir -p bin
go build -o bin/fee-processor ./cmd/processor
go build -o bin/duckdb-sink ./cmd/duckdb-sink
sed \
  -e "s/__START_LEDGER__/$1/" \
  -e "s/__END_LEDGER__/$2/" \
  pipeline.archive.template.yaml > pipeline.archive.generated.yaml

flowctl validate pipeline.archive.generated.yaml
exec flowctl run pipeline.archive.generated.yaml --control-plane-port 0 --no-persistence
