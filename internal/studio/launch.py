"""Private entry point for the Studio engine. No modification of site-packages."""
import json
import os
import signal
import sys
import threading
from pathlib import Path


def install_task_worker(reservation, tools_enabled=True):
    """Only the owner database is scheduled by the desktop.

    Keep Studio's original per-account executor, cancellation, permission
    checks and heartbeat. Its owner worker can take only an occurrence already
    reserved by Go. No site-package or external server is changed.
    """
    from storage import scheduled_tasks_db as db
    from utils.account_context import is_owner_context

    original = db.poll

    def studio_task(task):
        # Mirror Go usesAgent. A native grant is never a Studio permission,
        # even when it was valid before the edit.
        if (task is None or task["owner_subject"] != "unsloth"
                or task["bq_native_tools"] != 0 or task["bq_knowledge_id"]
                or task["bq_tool_grant"]):
            return False
        try:
            tools = json.loads(task["tools_json"])
            servers = json.loads(task["mcp_server_ids_json"])
        except (TypeError, ValueError):
            return False
        if not isinstance(tools, list) or not isinstance(servers, list):
            return False
        if "search_knowledge_base" in tools or any(
                not isinstance(key, str) or key.startswith("bqm-") for key in servers):
            return False
        return tools_enabled or not (tools or servers or task["skills_json"] or task["web_search"])

    def poll(now, stale_before, worker_id, next_run_after):
        if not is_owner_context():
            return original(now, stale_before, worker_id, next_run_after)
        with db._connect() as conn:
            # Avoid the writer lock on an idle poll. This hint confers no
            # authority: re-read the same occurrence after acquiring it.
            pending = "status='running' AND worker_id=?"
            row = conn.execute(
                f"SELECT id FROM scheduled_task_runs WHERE {pending} LIMIT 1", (reservation,)
            ).fetchone()
            if row is None:
                return None, now + 1000
            conn.execute("BEGIN IMMEDIATE")
            key = (row["id"], reservation)
            run = conn.execute(
                f"SELECT * FROM scheduled_task_runs WHERE id=? AND {pending}", key
            ).fetchone()
            if run is None:
                conn.rollback()
                return None, now + 1000

            # Go installs the pending record in the claim transaction.
            # Any intervening task write consumes it, including a change
            # back to the same configuration with an identical timestamp.
            task = conn.execute(
                "SELECT t.* FROM scheduled_tasks t JOIN bq_studio_pending p ON p.task_id=t.id"
                " WHERE p.run_id=? AND p.reservation=? AND t.id=? AND p.task_updated_at=t.updated_at"
                " AND p.allow_model_load=?",
                (*key, run["task_id"], run["allow_model_load"]),
            ).fetchone()
            if (not studio_task(task) or run["heartbeat_at"] is None
                    or run["heartbeat_at"] < stale_before):
                conn.execute(
                    "UPDATE scheduled_task_runs SET status='failed',finished_at=?,error_code='task_changed',"
                    f" error='Studio 预留已失效，请检查任务配置与权限' WHERE id=? AND {pending}",
                    (now, *key),
                )
                conn.commit()
                return None, now + 1000

            # Materialize the authorized snapshot inside the same transaction
            # as the worker change. A later edit cannot alter this execution.
            changed = conn.execute(
                f"UPDATE scheduled_task_runs SET worker_id=?, heartbeat_at=? WHERE id=? AND {pending}",
                (worker_id, now, *key),
            )
            if changed.rowcount != 1:
                conn.rollback()
                return None, now + 1000
            run = conn.execute(
                "SELECT * FROM scheduled_task_runs WHERE id=?", (row["id"],)
            ).fetchone()
            try:
                claimed = db._task_from_row(task), db._run_from_row(run)
            except Exception:
                # Do not retry an unreadable row on every poll or expose
                # details from the task in an error message.
                conn.execute(
                    "UPDATE scheduled_task_runs SET worker_id=?,status='failed',finished_at=?,"
                    " error_code='handoff_failed',error='Studio 无法读取本次任务' WHERE id=?",
                    (reservation, now, row["id"]),
                )
                conn.commit()
                return None, now + 1000
            conn.execute(
                "INSERT INTO bq_studio_handoffs(run_id,reservation,worker_id) VALUES(?,?,?)",
                (*key, worker_id),
            )
            conn.commit()
            return claimed, now

    db.poll = poll


def start():
    cfg = json.loads(sys.stdin.readline())
    if cfg.get("folder_key"):
        os.environ["UNSLOTH_STUDIO_NATIVE_PATH_LEASE_SECRET"] = cfg.pop("folder_key")
    import studio
    base = Path(studio.__file__).resolve().parent / "backend"
    sys.path.insert(0, str(base))
    import run
    from utils.paths import studio_root
    if studio_root().resolve() != Path(os.environ["UNSLOTH_STUDIO_HOME"]).resolve():
        raise RuntimeError("Unexpected Studio workspace")
    install_task_worker(cfg["task_worker"], cfg["tools"])
    parent = cfg["parent"]
    stopped = threading.Event()

    def watch_parent():
        while not stopped.wait(2):
            if os.getppid() != parent:
                os.kill(os.getpid(), signal.SIGTERM)
                return

    threading.Thread(target=watch_parent, daemon=True).start()
    # Studio consumes the initial password on stdin, only on a fresh installation.
    app = run.run_server(
        host="127.0.0.1", port=cfg["port"], silent=True,
        cloudflare=None, password="-" if cfg["init"] else None,
        enable_tools=None if cfg["tools"] else False,
        abort_if_own_studio=True,
    )
    def shutdown(*_):
        if not stopped.is_set():
            stopped.set()
            app.state.trigger_shutdown()

    signal.signal(signal.SIGINT, shutdown)
    signal.signal(signal.SIGTERM, shutdown)
    print("BQTRAIN_PORT=" + str(app.state.server_port), flush=True)
    while not run._shutdown_event.wait(1):
        if not run._server_thread.is_alive():
            break
    stopped.set()
    run._wait_for_server_shutdown()


if __name__ == "__main__":
    start()
