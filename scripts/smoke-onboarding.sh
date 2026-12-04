#!/usr/bin/env bash
set -euo pipefail

TMP_DIR="${FLOWCTL_SMOKE_TMP_DIR:-$(mktemp -d)}"
mkdir -p "${TMP_DIR}"
DUCKDB_PID=""
POSTGRES_PID=""
POSTGRES_CONTAINER="flowctl-smoke-postgres"
DUCKDB_DB_PATH=""
DUCKDB_RUN_LOG=""
DUCKDB_COMPONENT_LOG_DIR=""

stop_component_processes() {
  pkill -f '/\.flowctl/components/(duckdb-consumer|postgres-consumer|contract-events-processor|stellar-live-source|raw-ledger-source)/.*/component' >/dev/null 2>&1 || true
}

cleanup() {
  local status=$?
  if [[ -n "${DUCKDB_PID}" ]]; then kill "${DUCKDB_PID}" >/dev/null 2>&1 || true; fi
  if [[ -n "${POSTGRES_PID}" ]]; then kill "${POSTGRES_PID}" >/dev/null 2>&1 || true; fi
  stop_component_processes
  docker rm -f "${POSTGRES_CONTAINER}" >/dev/null 2>&1 || true
  if [[ "${status}" == 0 ]]; then
    rm -rf "${TMP_DIR}"
  else
    echo "onboarding smoke diagnostics preserved at ${TMP_DIR}" >&2
  fi
  return "${status}"
}
trap cleanup EXIT

need() {
  command -v "$1" >/dev/null 2>&1 || { echo "missing required command: $1" >&2; exit 1; }
}

need go
need make
need perl

component_image_available() {
  local image_ref="$1"

  if command -v docker >/dev/null 2>&1; then
    docker manifest inspect "$image_ref" >/dev/null 2>&1
    return $?
  fi

  return 1
}

wait_for_control_plane() {
  local port="$1"
  local pid="$2"
  local log_path="$3"
  local timeout_seconds="${4:-120}"
  local start_time
  start_time=$(date +%s)

  while true; do
    if ./bin/flowctl status --control-plane-address 127.0.0.1 --control-plane-port "$port" >/dev/null 2>&1; then
      return 0
    fi

    if ! kill -0 "$pid" >/dev/null 2>&1; then
      echo "flowctl run exited before control plane on port $port became reachable" >&2
      tail -n 80 "$log_path" >&2 || true
      return 1
    fi

    if (( $(date +%s) - start_time >= timeout_seconds )); then
      echo "timed out waiting for control plane on port $port" >&2
      tail -n 80 "$log_path" >&2 || true
      return 1
    fi

    sleep 2
  done
}

wait_for_duckdb_unlock() {
  local db_path="$1"
  local timeout_seconds="${2:-120}"
  local start_time
  start_time=$(date +%s)

  while true; do
    if command -v lsof >/dev/null 2>&1; then
      if ! lsof "$db_path" >/dev/null 2>&1; then
        return 0
      fi
    elif command -v fuser >/dev/null 2>&1; then
      if ! fuser "$db_path" >/dev/null 2>&1; then
        return 0
      fi
    else
      if ! pgrep -f '/\.flowctl/components/duckdb-consumer/.*/component' >/dev/null 2>&1; then
        return 0
      fi
    fi

    if (( $(date +%s) - start_time >= timeout_seconds )); then
      echo "timed out waiting for DuckDB lock to clear: $db_path" >&2
      return 1
    fi

    sleep 2
  done
}

wait_for_run_exit() {
  local pid="$1"
  local log_path="$2"
  local timeout_seconds="${3:-300}"
  local start_time
  start_time=$(date +%s)

  while kill -0 "$pid" >/dev/null 2>&1; do
    local state
    state=$(ps -o stat= -p "$pid" 2>/dev/null | tr -d '[:space:]' || true)
    if [[ -z "$state" || "$state" == Z* ]]; then
      break
    fi
    if (( $(date +%s) - start_time >= timeout_seconds )); then
      echo "timed out waiting for bounded pipeline run to finish" >&2
      tail -n 80 "$log_path" >&2 || true
      return 124
    fi
    sleep 2
  done

  local status=0
  wait "$pid" || status=$?
  DUCKDB_PID=""
  return "$status"
}

dump_component_logs() {
  local log_dir="$1"
  local found=0
  shopt -s nullglob
  local logs=("${log_dir}"/*.log)
  shopt -u nullglob

  for log_path in "${logs[@]}"; do
    found=1
    echo "--- ${log_path}" >&2
    cat "${log_path}" >&2 || true
  done

  if [[ "${found}" == 0 ]]; then
    echo "no component logs were written under ${log_dir}" >&2
  fi
}

run_duckdb_smoke_attempt() {
  local attempt="$1"
  local run_log="${TMP_DIR}/duckdb-${attempt}.log"
  local component_log_dir="${TMP_DIR}/duckdb-component-logs-${attempt}"
  local pipeline_file="${TMP_DIR}/stellar-pipeline-${attempt}.yaml"
  local database_file="${TMP_DIR}/stellar-pipeline-${attempt}.duckdb"
  DUCKDB_RUN_LOG="${run_log}"
  DUCKDB_COMPONENT_LOG_DIR="${component_log_dir}"

  sed "s#${TMP_DIR}/stellar-pipeline.duckdb#${database_file}#g" \
    "${TMP_DIR}/stellar-pipeline.yaml" >"${pipeline_file}"

  local source_start source_end
  source_start=$(sed -nE '/sources:/,$s/^[[:space:]]*start_ledger:[[:space:]]*"?([0-9]+)"?.*/\1/p' "${pipeline_file}" | head -n 1)
  if [[ -z "${source_start}" ]]; then
    echo "flowctl init did not resolve a testnet start ledger" >&2
    return 1
  fi
  source_end=$((source_start + 100))
  SOURCE_END_LEDGER="${source_end}" perl -0pi -e '
    s/^([ \t]*)start_ledger:[^\n]*\n/$& . $1 . "end_ledger: $ENV{SOURCE_END_LEDGER}\n"/me;
    s/^([ \t]*)type: raw-ledger-source\@0\.2\.6[ \t]*\n/$& . $1 . "env:\n" . $1 . "  FLOWCTL_SOURCE_BOUNDED: \"true\"\n"/me;
  ' "${pipeline_file}"
  echo "Testnet smoke range: ${source_start}..$((source_end - 1))"

  echo "DuckDB smoke attempt ${attempt}/3"
  nohup ./bin/flowctl run --control-plane-port 9090 --no-persistence \
    --log-dir "${component_log_dir}" "${pipeline_file}" >"${run_log}" 2>&1 &
  DUCKDB_PID=$!

  if ! wait_for_control_plane 9090 "$DUCKDB_PID" "$run_log" 180; then
    dump_component_logs "${component_log_dir}"
    return 1
  fi
  if ! ./bin/flowctl processors list --endpoint 127.0.0.1:9090 >/dev/null; then
    echo "failed to list registered processors after control plane startup" >&2
    tail -n 80 "${run_log}" >&2 || true
    dump_component_logs "${component_log_dir}"
    return 1
  fi
  if ! ./bin/flowctl processors find --input stellar.ledger.v1 --endpoint 127.0.0.1:9090 >/dev/null; then
    echo "failed to find processors for stellar.ledger.v1" >&2
    dump_component_logs "${component_log_dir}"
    return 1
  fi
  if ! ./bin/flowctl processors find --output-type stellar.contract.events.v1 --endpoint 127.0.0.1:9090 >/dev/null; then
    echo "failed to find processors for stellar.contract.events.v1" >&2
    dump_component_logs "${component_log_dir}"
    return 1
  fi

  local run_status=0
  # raw-ledger-source is a long-running service even after it reaches end_ledger.
  # Let the bounded range stream, then stop flowctl cleanly so DuckDB can flush.
  for _ in $(seq 1 90); do
    if ! kill -0 "$DUCKDB_PID" >/dev/null 2>&1; then
      echo "flowctl run exited before the bounded smoke window completed" >&2
      tail -n 80 "${run_log}" >&2 || true
      stop_component_processes
      dump_component_logs "${component_log_dir}"
      return 1
    fi
    sleep 1
  done
  if [[ -n "${DUCKDB_PID}" ]]; then
    kill "${DUCKDB_PID}" >/dev/null 2>&1 || true
    wait "${DUCKDB_PID}" || true
    DUCKDB_PID=""
  fi
  if [[ ! -f "${database_file}" ]]; then
    echo "bounded testnet pipeline did not create its DuckDB file" >&2
    tail -n 80 "${run_log}" >&2 || true
    stop_component_processes
    dump_component_logs "${component_log_dir}"
    return 1
  fi
  stop_component_processes
  if ! wait_for_duckdb_unlock "${database_file}" 180; then
    return 1
  fi
  DUCKDB_DB_PATH="${database_file}"
  return 0
}

wait_for_postgres_events() {
  local container_name="$1"
  local pid="$2"
  local log_path="$3"
  local timeout_seconds="${4:-180}"
  local start_time
  start_time=$(date +%s)

  while true; do
    local pg_count
    pg_count=$(docker exec "$container_name" psql -U postgres -d stellar_events -tAc "SELECT COUNT(*) FROM contract_events;" 2>/dev/null || echo 0)
    if [[ -n "${pg_count}" && "${pg_count}" != "0" ]]; then
      return 0
    fi

    if ! kill -0 "$pid" >/dev/null 2>&1; then
      echo "flowctl run exited before PostgreSQL received events" >&2
      tail -n 80 "$log_path" >&2 || true
      return 1
    fi

    if (( $(date +%s) - start_time >= timeout_seconds )); then
      echo "timed out waiting for PostgreSQL events" >&2
      tail -n 80 "$log_path" >&2 || true
      return 1
    fi

    sleep 2
  done
}

query_duckdb() {
  local db_path="$1"
  local sql="$2"
  local attempt output

  for attempt in $(seq 1 30); do
    if command -v duckdb >/dev/null 2>&1; then
      if output=$(duckdb -readonly -csv "$db_path" "$sql" 2>/dev/null); then
        printf '%s\n' "$output" | tail -n 1 | tr -d '[:space:]'
        return
      fi
    elif command -v python3 >/dev/null 2>&1; then
      if output=$(python3 - <<PY 2>/dev/null
import duckdb
print(duckdb.connect(r'''$db_path''', read_only=True).execute(r'''$sql''').fetchone()[0])
PY
); then
        printf '%s\n' "$output" | tail -n 1 | tr -d '[:space:]'
        return
      fi
    else
      echo "need duckdb CLI or python3 with duckdb module" >&2
      exit 1
    fi

    sleep 1
  done

  echo "failed to query DuckDB after waiting for file lock to clear: $db_path" >&2
  return 1
}

if [[ ! -f "go.mod" || ! -f "Makefile" ]]; then
  echo "run from repository root" >&2
  exit 1
fi

echo "==> Build"
make build >/dev/null

echo "==> Validate README/example pipelines"
./bin/flowctl validate examples/quickstart/testnet-duckdb-pipeline.yaml >/dev/null
./bin/flowctl validate examples/quickstart/testnet-postgres-pipeline.yaml >/dev/null
./bin/flowctl validate schemas/cue/test-pipeline.yaml >/dev/null

if ./bin/flowctl validate schemas/cue/invalid-pipeline.yaml >/dev/null 2>&1; then
  echo "expected schemas/cue/invalid-pipeline.yaml to fail validation" >&2
  exit 1
fi

echo "==> Generate starter pipeline"
./bin/flowctl init --preset testnet-duckdb --file "${TMP_DIR}/stellar-pipeline.yaml" >/dev/null
perl -0pi -e "s#\./stellar-pipeline\.duckdb#${TMP_DIR}/stellar-pipeline.duckdb#g" "${TMP_DIR}/stellar-pipeline.yaml"

echo "==> DuckDB starter pipeline smoke"
attempt=1
while true; do
  if run_duckdb_smoke_attempt "${attempt}"; then
    break
  else
    attempt_status=$?
  fi

  if [[ "${attempt_status}" == 2 && "${attempt}" -lt 3 ]]; then
    echo "Testnet stream closed unexpectedly; retrying in 5 seconds" >&2
    sleep 5
    attempt=$((attempt + 1))
    continue
  fi

  exit 1
done

count=$(query_duckdb "${DUCKDB_DB_PATH}" "SELECT COUNT(*) FROM contract_events;")
if [[ -z "${count}" || "${count}" == "0" ]]; then
  echo "duckdb starter pipeline produced no contract events" >&2
  tail -n 40 "${DUCKDB_RUN_LOG}" >&2 || true
  dump_component_logs "${DUCKDB_COMPONENT_LOG_DIR}"
  exit 1
fi

echo "==> PostgreSQL starter pipeline smoke"
if command -v docker >/dev/null 2>&1; then
  if ! component_image_available "docker.io/withobsrvr/postgres-consumer:v1.0.0"; then
    echo "postgres component image is not publicly available; skipping postgres starter pipeline smoke"
    echo "onboarding smoke tests passed"
    exit 0
  fi
  docker rm -f "${POSTGRES_CONTAINER}" >/dev/null 2>&1 || true
  docker run --name "${POSTGRES_CONTAINER}" -e POSTGRES_PASSWORD=postgres -d postgres:16 >/dev/null
  for _ in $(seq 1 30); do
    if docker exec "${POSTGRES_CONTAINER}" pg_isready -U postgres >/dev/null 2>&1; then break; fi
    sleep 2
  done
  docker exec "${POSTGRES_CONTAINER}" createdb -U postgres stellar_events >/dev/null 2>&1 || true

  ./bin/flowctl init --preset testnet-postgres --file "${TMP_DIR}/postgres-pipeline.yaml" >/dev/null
  nohup ./bin/flowctl run --control-plane-port 9091 --no-persistence "${TMP_DIR}/postgres-pipeline.yaml" >"${TMP_DIR}/postgres.log" 2>&1 &
  POSTGRES_PID=$!
  wait_for_postgres_events "${POSTGRES_CONTAINER}" "$POSTGRES_PID" "${TMP_DIR}/postgres.log" 240
  kill "${POSTGRES_PID}" >/dev/null 2>&1 || true
  wait "${POSTGRES_PID}" || true
  POSTGRES_PID=""
  stop_component_processes

  pg_count=$(docker exec "${POSTGRES_CONTAINER}" psql -U postgres -d stellar_events -tAc "SELECT COUNT(*) FROM contract_events;")
  if [[ -z "${pg_count}" || "${pg_count}" == "0" ]]; then
    echo "postgres starter pipeline produced no contract events" >&2
    tail -n 40 "${TMP_DIR}/postgres.log" >&2 || true
    exit 1
  fi
else
  echo "docker not available; skipping postgres starter pipeline smoke"
fi

echo "onboarding smoke tests passed"
