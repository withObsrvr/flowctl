"""Deterministic bounded source and replay-safe SQLite sink (fixture only)."""
import json
import os
from pathlib import Path
import sqlite3
import sys


def publish(kind, stream, first, last):
    target = Path(os.environ["FLOWCTL_DELIVERY_RECEIPT"])
    temp = target.with_suffix(".tmp")
    temp.write_text(json.dumps({
        "_schema": "flowctl.delivery.v1", "kind": kind,
        "run_id": os.environ["FLOWCTL_DELIVERY_RUN_ID"],
        "component_id": os.environ["FLOWCTL_COMPONENT_ID"],
        "stream": stream, "from": first, "through": last,
    }), encoding="utf-8")
    temp.replace(target)


def main():
    stream = os.environ["FLOWCTL_DELIVERY_STREAM"]
    first = int(os.environ["FLOWCTL_DELIVERY_FROM"])
    last = int(os.environ["FLOWCTL_DELIVERY_THROUGH"])
    mode = sys.argv[1]
    if mode == "source":
        if last > 6:
            raise ValueError("fixture only covers positions 1–6")
        for position in range(first, last + 1):
            if position in {1, 3, 4}:
                print(json.dumps({"position": position}))
        sys.stdout.flush()
        publish("source_complete", stream, first, last)
    elif mode == "sink":
        with sqlite3.connect(sys.argv[2]) as db:
            db.execute("PRAGMA synchronous=FULL")
            db.execute("CREATE TABLE IF NOT EXISTS events "
                       "(stream TEXT NOT NULL, position INTEGER NOT NULL, "
                       "PRIMARY KEY(stream, position))")
            for line in sys.stdin:
                position = json.loads(line)["position"]
                if type(position) is not int or not first <= position <= last:
                    raise ValueError("record outside the assigned range")
                db.execute("INSERT OR IGNORE INTO events VALUES (?, ?)", (stream, position))
            db.commit()
        publish("sink_committed", stream, first, last)
    else:
        raise ValueError("unknown fixture role")


if __name__ == "__main__":
    main()
