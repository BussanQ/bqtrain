"""BQTrain Unreal Python adapter. Load from Content/Python in the editor."""

import base64
import http.client
import json
import math
import re
import time
import uuid
from pathlib import Path

import unreal

_session = {}


def _request(port, key, path, body):
    http = http_client(port)
    try:
        http.request(
            "POST",
            "/" + path,
            json.dumps(body, separators=(",", ":")).encode("utf-8"),
            {"Content-Type": "application/json", "Authorization": "Bearer " + key},
        )
        response = http.getresponse()
        if response.status != 200:
            raise ConnectionError(response.status)
        return json.loads(response.read(262145))
    finally:
        http.close()


def http_client(port):
    return http.client.HTTPConnection("127.0.0.1", port, timeout=0.75)


def _xyz(v):
    return [v.x, v.y, v.z]


def _describe(a):
    angles = a.get_actor_rotation()
    return {
        "name": a.get_actor_label(),
        "kind": a.get_class().get_name(),
        "position": _xyz(a.get_actor_location()),
        "scale": _xyz(a.get_actor_scale3d()),
        "rotation_degrees": [angles.roll, angles.pitch, angles.yaw],
    }


def _move_camera(args):
    editor = unreal.get_editor_subsystem(unreal.UnrealEditorSubsystem)
    pos, rot = editor.get_level_viewport_camera_info()
    kind, dx, dy = args["kind"], args["dx"], args["dy"]
    yaw = math.radians(rot.yaw)
    if kind == "orbit":
        rot.yaw += dx * 165
        rot.pitch = max(-89.9, min(89.9, rot.pitch - dy * 165))
    elif kind == "pan":
        pos.x -= math.sin(yaw) * dx * 800
        pos.y += math.cos(yaw) * dx * 800
        pos.z += dy * 800
    elif kind == "zoom":
        direction = unreal.MathLibrary.get_forward_vector(rot)
        pos.x -= direction.x * dy * 600
        pos.y -= direction.y * dy * 600
        pos.z -= direction.z * dy * 600
    elif kind == "focus":
        selected = unreal.get_editor_subsystem(unreal.EditorActorSubsystem).get_selected_level_actors()
        target = selected[0].get_actor_location() if selected else unreal.Vector()
        rot = unreal.MathLibrary.find_look_at_rotation(pos, target)
    editor.set_level_viewport_camera_info(pos, rot)
    return {"ok": True}


def operate(method, args):
    level = unreal.get_editor_subsystem(unreal.EditorActorSubsystem)
    actors = level.get_all_level_actors()
    if method == "gesture":
        return _move_camera(args)
    if method == "get_scene":
        return {
            "count": len(actors),
            "actors": [_describe(a) for a in list(actors)[:240]],
        }
    add = method == "add_actors"
    if not add and method != "update_actors":
        raise ValueError("Unknown operation")
    labels = {}
    for actor in actors:
        label = actor.get_actor_label()
        labels[label] = None if label in labels else actor
    shapes = {
        "cube": "Cube",
        "sphere": "Sphere",
        "plane": "Plane",
        "cone": "Cone",
        "cylinder": "Cylinder",
    }
    plan = []
    for row in args["objects"]:
        name = row["name"]
        if add:
            if name in labels:
                raise ValueError("Name already used")
            mesh = unreal.load_asset("/Engine/BasicShapes/" + shapes[row["kind"]])
            if not mesh:
                raise ValueError("Missing engine primitive")
            plan.append((row, mesh))
        else:
            actor = labels.get(name)
            if not actor or not isinstance(actor, unreal.StaticMeshActor):
                raise ValueError("Expected a unique static mesh actor")
            plan.append((row, actor))
    changed = []
    with unreal.ScopedEditorTransaction("BQTrain") as transaction:
        try:
            for row, value in plan:
                if add:
                    actor = level.spawn_actor_from_object(value, unreal.Vector(*row["position"]))
                    actor.set_actor_label(row["name"])
                else:
                    actor = value
                    actor.modify()
                if "position" in row:
                    actor.set_actor_location(unreal.Vector(*row["position"]), False, True)
                if "rotation_degrees" in row:
                    x, y, z = row["rotation_degrees"]
                    actor.set_actor_rotation(unreal.Rotator(roll=x, pitch=y, yaw=z), True)
                if "scale" in row:
                    actor.set_actor_scale3d(unreal.Vector(*row["scale"]))
                changed.append(actor.get_actor_label())
        except Exception:
            transaction.cancel()
            raise
    return {"changed": changed}


def _capture(body, now):
    task = _session.get("task")
    if task:
        if not task.is_task_done():
            return
        file = _session.pop("path")
        _session.pop("task")
        if file.exists():
            try:
                if file.stat().st_size <= 2200000:
                    body["frame"] = base64.b64encode(file.read_bytes()).decode("ascii")
            finally:
                file.unlink(missing_ok=True)
    if now < _session.get("capture_at", 0):
        return
    _session["capture_at"] = now + 1.5
    file = Path(unreal.Paths.convert_relative_path_to_full(unreal.Paths.project_saved_dir())) / (
        "BQTrain-" + uuid.uuid4().hex + ".png"
    )
    _session["task"] = unreal.AutomationLibrary.take_high_res_screenshot(
        960, 540, str(file), force_game_view=False
    )
    _session["path"] = file


def _tick(_delta):
    now = time.monotonic()
    if not _session or now < _session.get("next", 0):
        return
    _session["next"] = now + 0.3
    try:
        editor = unreal.get_editor_subsystem(unreal.UnrealEditorSubsystem)
        scene = editor.get_editor_world().get_name()
        body = {"scene": scene, "reply": _session.pop("reply", None)}
        if _session.get("preview", True):
            try:
                _capture(body, now)
            except Exception:
                _session["preview"] = False
        result = _request(_session["port"], _session["token"], "tick", body)
        cmd = result.get("command")
        if cmd:
            try:
                output = operate(cmd["method"], cmd["arguments"])
                _session["reply"] = {"id": cmd["id"], "result": output}
            except Exception:
                _session["reply"] = {"id": cmd["id"], "error": "scene"}
    except Exception:
        disconnect()


def connect(code):
    """Pair the active level with the temporary code from BQTrain."""
    disconnect()
    if not re.fullmatch(r"[0-9]{1,5}-[0-9a-f]{48}", code.strip()):
        raise ValueError("Check pairing code")
    port, key = code.strip().split("-")
    result = _request(int(port), key, "pair", {"editor": "unreal"})
    _session.update(port=int(port), token=result["token"])
    _session["handle"] = unreal.register_slate_post_tick_callback(_tick)


def disconnect():
    if "handle" in _session:
        unreal.unregister_slate_post_tick_callback(_session["handle"])
    path = _session.get("path")
    _session.clear()
    if path:
        path.unlink(missing_ok=True)
