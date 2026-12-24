"""Private entry point for the Studio engine. No modification of site-packages."""
import json
import os
import signal
import sys
import threading
from pathlib import Path


def install_task_worker(reservation):
    """Only the owner database is scheduled by the desktop.

    Keep Studio's original per-account executor, cancellation, permission
    checks and heartbeat. Its owner worker can take only an occurrence already
    reserved by Go. No site-package or external server is changed.
    """
    from storage import scheduled_tasks_db as db
    from utils.account_context import is_owner_context

    original = db.poll

    def poll(now, stale_before, worker_id, next_run_after):
        if not is_owner_context():
            return original(now, stale_before, worker_id, next_run_after)
        with db._connect() as conn:
            pending = "status='running' AND worker_id=?"
            row = conn.execute(
                f"SELECT id FROM scheduled_task_runs WHERE {pending} LIMIT 1", (reservation,)
            ).fetchone()
            if row is None:
                return None, now + 1000
            conn.execute("BEGIN IMMEDIATE")
            changed = conn.execute(
                f"UPDATE scheduled_task_runs SET worker_id=?, heartbeat_at=? WHERE id=? AND {pending}",
                (worker_id, now, row["id"], reservation),
            )
            if changed.rowcount != 1:
                return None, now + 1000
            # Studio uses its own worker id for heartbeats and settlement.
            # Persist both identities atomically with the ownership change.
            conn.execute(
                "INSERT OR REPLACE INTO bq_studio_handoffs(run_id,reservation,worker_id)"
                " VALUES(?,?,?)",
                (row["id"], reservation, worker_id),
            )
            run = conn.execute(
                "SELECT * FROM scheduled_task_runs WHERE id=?", (row["id"],)
            ).fetchone()
            task = conn.execute(
                "SELECT * FROM scheduled_tasks WHERE id=?", (run["task_id"],)
            ).fetchone()
            return (db._task_from_row(task), db._run_from_row(run)), now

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
    install_task_worker(cfg["task_worker"])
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
