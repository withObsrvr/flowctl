"""Run a built flowctl against deterministic SQLite interruption barriers."""
import json
import os
from pathlib import Path
import signal
import sqlite3
import subprocess
import sys
import tempfile
import time

DIR = Path(__file__).resolve().parent
FLOW = Path(sys.argv[1]).resolve()


def keys(path):
    with sqlite3.connect(path) as db:
        return [row[0] for row in db.execute("SELECT position FROM events ORDER BY position")]


def scenario(phase):
    with tempfile.TemporaryDirectory() as root:
        tmp = Path(root)
        env = dict(os.environ, HOME=root)
        db = tmp / "sink.db"
        ready = tmp / "barrier.json"
        common = [str(FLOW), "run", "--control-plane-port", "0", "--db-path", str(tmp / "runs.db")]
        cfg = tmp / "pipe.json"

        def config(through):
            cfg.write_text(json.dumps({
                "apiVersion": "flowctl/v1", "kind": "Pipeline", "metadata": {"name": "crash-fixture"},
                "spec": {
                    "driver": "stdio", "delivery": {"stream": "testnet:fixture", "from": 1, "through": through,
                        "checkpoint": {"path": str(tmp / "checkpoint.db"), "revision": "crash-v1"}},
                    "sources": [{"id": "origin", "command": [sys.executable, str(DIR / "interrupt_fixture.py"), "source_complete"]}],
                    "sinks": [{"id": "store", "command": [sys.executable, str(DIR / "interrupt_fixture.py"), "sink_committed", str(db)]}],
                },
            }), encoding="utf-8")

        def run():
            r = subprocess.run(common + [str(cfg)], cwd=root, env=env, capture_output=True, text=True, timeout=15, check=False)
            if r.returncode != 0:
                raise RuntimeError(r.stderr)
            return r.stderr

        config(2)
        assert "committed checkpoint through 2" in run()
        assert keys(db) == [1]
        config(6)
        logs = tmp / "crash.log"
        with logs.open("wb") as output:
            child = subprocess.Popen(common + [str(cfg)], cwd=root, env=dict(env, FIXTURE_INTERRUPT_PHASE=phase, FIXTURE_BARRIER=str(ready)), stdout=subprocess.DEVNULL, stderr=output, start_new_session=True)
            until = time.monotonic() + 12
            try:
                while not ready.exists():
                    if child.poll() is not None or time.monotonic() >= until:
                        raise RuntimeError("barrier was not reached:\n" + logs.read_text(encoding="utf-8"))
                    time.sleep(0.02)
                assert json.loads(ready.read_text(encoding="utf-8"))["phase"] == phase
                assert child.poll() is None
            finally:
                if child.poll() is None:
                    os.killpg(child.pid, signal.SIGKILL)
                child.wait(timeout=5)
        assert child.returncode == -signal.SIGKILL
        assert keys(db) == ([1] if phase == "before_sink_commit" else [1, 3, 4])
        recovered = run()
        assert "processing source positions 3..6" in recovered
        assert "committed checkpoint through 6" in recovered
        assert keys(db) == [1, 3, 4]
        assert "no stages started" in run()
        print(f"{phase}: SIGKILL, correct replay window, exact durable rows, covered rerun skipped")


def retry_scenario(mode):
    with tempfile.TemporaryDirectory() as root:
        tmp = Path(root)
        db = tmp / "sink.db"
        cfg = tmp / "pipe.json"
        log = tmp / "attempts.ndjson"
        env = dict(os.environ, HOME=root)
        common = [str(FLOW), "run", "--control-plane-port", "0", "--db-path", str(tmp / "runs.db"), str(cfg)]
        delivery = {"stream": "testnet:fixture", "from": 1, "through": 2,
                    "checkpoint": {"path": str(tmp / "checkpoint.db"), "revision": "retry-v1"}}
        config = {
            "apiVersion": "flowctl/v1", "kind": "Pipeline", "metadata": {"name": "retry-fixture"},
            "spec": {
                "driver": "stdio", "delivery": delivery,
                "sources": [{"id": "origin", "command": [sys.executable, str(DIR / "interrupt_fixture.py"), "source_complete"]}],
                "sinks": [{"id": "store", "command": [sys.executable, str(DIR / "interrupt_fixture.py"), "sink_committed", str(db)]}],
            },
        }

        def run(run_env):
            cfg.write_text(json.dumps(config), encoding="utf-8")
            return subprocess.run(common, cwd=root, env=run_env, capture_output=True, text=True, timeout=15, check=False)

        seed = run(env)
        assert seed.returncode == 0 and "committed checkpoint through 2" in seed.stderr, seed.stderr
        delivery["through"] = 6
        if mode != "one_default_attempt":
            delivery["retry"] = {"attempts": 2, "replay_safe_sink": True}
        if mode == "wrong_stream":
            delivery["stream"] = "pubnet:wrong"
        attempt_env = dict(env, FIXTURE_ATTEMPT_LOG=str(log))
        if mode == "budget_exhausted":
            attempt_env["FIXTURE_FAIL_ALWAYS"] = "1"
        else:
            attempt_env["FIXTURE_FAIL_ONCE"] = str(tmp / "first-failure")
        operation = run(attempt_env)
        attempts = [json.loads(line) for line in log.read_text(encoding="utf-8").splitlines()] if log.exists() else []
        want = 0 if mode == "wrong_stream" else 1 if mode == "one_default_attempt" else 2
        assert len(attempts) == want, operation.stderr
        assert all((entry["from"], entry["through"]) == (3, 6) for entry in attempts), attempts
        assert len({entry["run_id"] for entry in attempts}) == want, attempts
        if mode == "retry_succeeds":
            assert operation.returncode == 0 and "committed checkpoint through 6" in operation.stderr, operation.stderr
        else:
            assert operation.returncode != 0 and "committed checkpoint through 6" not in operation.stderr, operation.stderr
            delivery["stream"] = "testnet:fixture"
            repair = run(env)
            assert repair.returncode == 0 and "processing source positions 3..6" in repair.stderr, repair.stderr
        assert keys(db) == [1, 3, 4]
        repeat = run(env)
        assert repeat.returncode == 0 and "no stages started" in repeat.stderr, repeat.stderr
        print(f"{mode}: {want} expected attempt(s), exact durable rows, covered rerun skipped")


for requested in ("before_sink_commit", "after_sink_commit"):
    scenario(requested)

for requested in ("retry_succeeds", "budget_exhausted", "one_default_attempt", "wrong_stream"):
    retry_scenario(requested)
