"""Run only the embedded owner poll against a temporary Go fixture database."""
import json
import runpy
import sqlite3
import sys
import time
import types

_, path, reservation, mode = sys.argv


def pause(point):
    if mode == point:
        print("paused", flush=True)
        assert input() == "resume"


class Connection(sqlite3.Connection):
    def execute(self, sql, *args):
        if sql == "BEGIN IMMEDIATE":
            pause("before-lock")
        return super().execute(sql, *args)


def convert(task):
    assert conn.in_transaction
    if mode == "conversion":
        raise ValueError("synthetic unreadable task")
    pause("before-commit")
    return dict(task)


conn = sqlite3.connect(path, factory=Connection, isolation_level=None)
conn.row_factory = sqlite3.Row
db = types.SimpleNamespace(
    poll=lambda *args: ("member", 0), _connect=lambda: conn,
    _task_from_row=convert, _run_from_row=dict,
)
sys.modules["storage"] = types.SimpleNamespace(scheduled_tasks_db=db)
sys.modules["utils.account_context"] = types.SimpleNamespace(is_owner_context=lambda: mode != "member")
runpy.run_path("../studio/launch.py")["install_task_worker"](reservation, mode != "disabled")
now = int(time.time() * 1000)
result, _ = db.poll(now, now - 120000, "mock-worker", None)
assert not conn.in_transaction
conn.close()
print(json.dumps({"result": result}))
