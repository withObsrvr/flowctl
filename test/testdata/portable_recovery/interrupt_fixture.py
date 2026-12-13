"""Local-only terminal barriers for the portable delivery crash test."""
import json
import os
from pathlib import Path
import sqlite3
import sys
import time


def publish(path, payload):
    pending = path.with_suffix(path.suffix + ".tmp")
    pending.write_text(json.dumps(payload), encoding="utf-8")
    pending.replace(path)


def barrier(phase):
    if os.environ.get("FIXTURE_INTERRUPT_PHASE") != phase:
        return
    publish(Path(os.environ["FIXTURE_BARRIER"]), {"phase": phase, "pid": os.getpid()})
    # Tests kill only this fixture's isolated process group. Bound the wait
    # if the test harness goes away; never publish a success receipt from it.
    time.sleep(30)
    raise TimeoutError("test harness did not stop at requested barrier")


def main():
    stream = os.environ["FLOWCTL_DELIVERY_STREAM"]
    begin = int(os.environ["FLOWCTL_DELIVERY_FROM"])
    end = int(os.environ["FLOWCTL_DELIVERY_THROUGH"])
    kind = sys.argv[1]
    run_id = os.environ.get("FLOWCTL_DELIVERY_RUN_ID") or os.environ["FLOWCTL_RUN_ID"]
    receipt = {
        "_schema": "flowctl.delivery.v1", "kind": kind, "run_id": run_id,
        "component_id": os.environ["FLOWCTL_COMPONENT_ID"],
        "stream": stream, "from": begin, "through": end,
    }
    if kind == "source_complete":
        for position in range(begin, end + 1):
            if position in {1, 3, 4}:
                print(json.dumps({"position": position}))
        sys.stdout.flush()
    elif kind == "sink_committed":
        tracking = os.environ.get("FIXTURE_ATTEMPT_LOG")
        if tracking:
            with open(tracking, "a", encoding="utf-8") as handle:
                handle.write(json.dumps({"run_id": run_id, "from": begin, "through": end}) + "\n")
        with sqlite3.connect(sys.argv[2]) as db:
            db.execute("PRAGMA synchronous=FULL")
            db.execute("CREATE TABLE IF NOT EXISTS events (position INTEGER PRIMARY KEY)")
            for line in sys.stdin:
                position = json.loads(line)["position"]
                if type(position) is not int or not begin <= position <= end:
                    raise ValueError("record outside assigned range")
                db.execute("INSERT OR IGNORE INTO events VALUES (?)", (position,))
            barrier("before_sink_commit")
            db.commit()
            barrier("after_sink_commit")
        if os.environ.get("FIXTURE_FAIL_ALWAYS"):
            raise RuntimeError("intentional persistent failure after sink commit")
        fail_once = os.environ.get("FIXTURE_FAIL_ONCE")
        if fail_once:
            try:
                Path(fail_once).touch(exist_ok=False)
            except FileExistsError:
                pass
            else:
                raise RuntimeError("intentional one-time failure after sink commit")
    else:
        raise ValueError("unknown test role")
    publish(Path(os.environ["FLOWCTL_DELIVERY_RECEIPT"]), receipt)


if __name__ == "__main__":
    main()
