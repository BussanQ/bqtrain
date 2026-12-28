"""Minimal Blender API adapter for BQTrain's loopback preview."""

import base64
import http.client
import json
import math
import re
import struct
import zlib

import bpy
from mathutils import Euler, Vector

bl_info = {
    "name": "BQTrain",
    "author": "BQTrain",
    "version": (1, 0, 0),
    "blender": (4, 2, 0),
    "location": "3D View > Sidebar > BQTrain",
    "description": "Pair this scene with a local BQTrain preview",
    "category": "3D View",
}
_state = {}


def _rpc(port, token, path, data):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=0.7)
    try:
        conn.request(
            "POST",
            "/" + path,
            json.dumps(data, separators=(",", ":")).encode(),
            {"Authorization": "Bearer " + token, "Content-Type": "application/json"},
        )
        res = conn.getresponse()
        if res.status != 200:
            raise ConnectionError(res.status)
        return json.loads(res.read(262145))
    finally:
        conn.close()


def _viewport():
    for window in bpy.context.window_manager.windows:
        for area in window.screen.areas:
            if area.type == "VIEW_3D":
                for region in area.regions:
                    if region.type == "WINDOW" and region.width > 0 and region.height > 0:
                        return window, area, region
    return None


def _capture(view):
    if not view:
        return None
    window, _, region = view
    if not hasattr(window, "screenshot"):
        # 4.x can save a single editor area to an image.
        import os
        import tempfile

        with tempfile.TemporaryDirectory() as folder:
            path = os.path.join(folder, "view.png")
            with bpy.context.temp_override(window=window, area=view[1], region=region):
                bpy.ops.screen.screenshot_area(filepath=path)
            if not os.path.exists(path) or os.path.getsize(path) > 2200000:
                return None
            with open(path, "rb") as fp:
                return base64.b64encode(fp.read()).decode("ascii")
    import numpy as np

    x, y, width, height = region.x, region.y, region.width, region.height
    pixels = window.screenshot(region=((x, y), (x + width, y + height)), use_alpha=True)
    step = max(1, math.ceil(max(width, height) / 960))
    rgb = np.asarray(pixels)[::-step, ::step, :3]
    h, w, _ = rgb.shape
    rows = b"".join(b"\0" + row.tobytes() for row in rgb)

    def block(label, data):
        return struct.pack(">I", len(data)) + label + data + struct.pack(">I", zlib.crc32(label + data))

    img = b"\x89PNG\r\n\x1a\n"
    img += block(b"IHDR", struct.pack(">2I5B", w, h, 8, 2, 0, 0, 0))
    img += block(b"IDAT", zlib.compress(rows, 2))
    img += block(b"IEND", b"")
    return base64.b64encode(img).decode("ascii")


def _gesture(data):
    view = _viewport()
    if not view:
        raise RuntimeError("Viewport unavailable")
    _, area, _ = view
    camera = area.spaces.active.region_3d
    kind = data["kind"]
    dx, dy = data["dx"], data["dy"]
    if kind == "orbit":
        delta = Euler((dy * 3, 0, dx * 3), "XYZ").to_quaternion()
        camera.view_rotation = delta @ camera.view_rotation
    elif kind == "pan":
        offset = camera.view_rotation @ Vector((-dx, dy, 0))
        camera.view_location += offset * (2 * camera.view_distance)
    elif kind == "zoom":
        camera.view_distance = max(0.01, min(1e5, camera.view_distance * math.exp(dy)))
    elif kind == "focus":
        active = bpy.context.view_layer.objects.active
        camera.view_location = active.matrix_world.translation if active else (0, 0, 0)
    area.tag_redraw()
    return {"ok": True}


def _paint(obj, val):
    rgb = tuple((c / 255) ** 2.2 for c in bytes.fromhex(val[1:])) + (1.0,)
    obj.color = rgb
    mat = bpy.data.materials.new("BQTrain " + val)
    mat.diffuse_color = rgb
    if obj.material_slots:
        slot = obj.material_slots[0]
        slot.link = "OBJECT"
        slot.material = mat
    else:
        obj.data.materials.append(mat)


def operate(method, args):
    scene = bpy.context.scene
    if method == "get_scene":
        return {
            "scene": scene.name,
            "count": len(scene.objects),
            "objects": [
                {
                    "name": item.name,
                    "type": item.type,
                    "position": list(item.location),
                    "scale": list(item.scale),
                    "rotation_degrees": [math.degrees(y) for y in item.rotation_euler],
                }
                for item in list(scene.objects)[:240]
            ],
        }
    if method == "gesture":
        return _gesture(args)
    add = method == "add_meshes"
    if not add and method != "update_meshes" or bpy.context.mode != "OBJECT":
        raise ValueError("Object mode required")
    ops = {
        "cube": bpy.ops.mesh.primitive_cube_add,
        "sphere": bpy.ops.mesh.primitive_uv_sphere_add,
        "ico_sphere": bpy.ops.mesh.primitive_ico_sphere_add,
        "cylinder": bpy.ops.mesh.primitive_cylinder_add,
        "cone": bpy.ops.mesh.primitive_cone_add,
        "torus": bpy.ops.mesh.primitive_torus_add,
    }
    for row in args["objects"]:
        name = row["name"]
        if add:
            if row["kind"] not in ops or name in bpy.data.objects:
                raise ValueError("Invalid or duplicate primitive")
        elif name not in scene.objects or scene.objects[name].type != "MESH":
            raise ValueError("Unknown mesh")
    names = []
    for row in args["objects"]:
        if add:
            ops[row["kind"]](location=row["position"])
            obj = bpy.context.active_object
            obj.name = row["name"]
        else:
            obj = scene.objects[row["name"]]
        if "position" in row:
            obj.location = row["position"]
        if "scale" in row:
            obj.scale = row["scale"]
        if "rotation_degrees" in row:
            obj.rotation_mode = "XYZ"
            obj.rotation_euler = tuple(math.radians(a) for a in row["rotation_degrees"])
        if "color" in row:
            _paint(obj, row["color"])
        names.append(obj.name)
    bpy.context.view_layer.update()
    if not bpy.app.background and bpy.ops.ed.undo_push.poll():
        bpy.ops.ed.undo_push(message="BQTrain")
    return {"changed": names}


def _tick():
    if not _state:
        return None
    try:
        msg = {"scene": bpy.context.scene.name, "reply": _state.pop("reply", None)}
        if _state.get("preview", True):
            try:
                msg["frame"] = _capture(_viewport())
            except Exception:
                _state["preview"] = False
        result = _rpc(_state["port"], _state["token"], "tick", msg)
        op = result.get("command")
        if op:
            try:
                data = operate(op["method"], op["arguments"])
                _state["reply"] = {"id": op["id"], "result": data}
            except Exception:
                _state["reply"] = {"id": op["id"], "error": "scene"}
        return 0.07 if op else 0.28
    except Exception:
        _state.clear()
        return None


class BQTRAIN_OT_connect(bpy.types.Operator):
    bl_idname = "bqtrain.connect"
    bl_label = "Pair scene"

    def execute(self, context):
        wm = context.window_manager
        text = wm.bqtrain_code.strip()
        wm.bqtrain_code = ""
        if not re.fullmatch(r"[0-9]{1,5}-[0-9a-f]{48}", text):
            self.report({"ERROR"}, "Check the pairing code")
            return {"CANCELLED"}
        port, code = text.split("-")
        try:
            grant = _rpc(int(port), code, "pair", {"editor": "blender"})
            _state.update(port=int(port), token=grant["token"])
        except Exception:
            self.report({"ERROR"}, "Unable to pair. Reopen the preview in BQTrain.")
            return {"CANCELLED"}
        if not bpy.app.timers.is_registered(_tick):
            bpy.app.timers.register(_tick)
        return {"FINISHED"}


class BQTRAIN_OT_disconnect(bpy.types.Operator):
    bl_idname = "bqtrain.disconnect"
    bl_label = "Disconnect"

    def execute(self, context):
        _state.clear()
        return {"FINISHED"}


class BQTRAIN_PT_scene(bpy.types.Panel):
    bl_label = "BQTrain"
    bl_idname = "BQTRAIN_PT_scene"
    bl_category = "BQTrain"
    bl_space_type = "VIEW_3D"
    bl_region_type = "UI"

    def draw(self, context):
        if _state:
            self.layout.label(text="Sharing active 3D scene")
            self.layout.operator("bqtrain.disconnect")
        else:
            self.layout.label(text="Allow scene preview and edits")
            self.layout.prop(context.window_manager, "bqtrain_code")
            self.layout.operator("bqtrain.connect")


classes = (BQTRAIN_OT_connect, BQTRAIN_OT_disconnect, BQTRAIN_PT_scene)


def register():
    bpy.types.WindowManager.bqtrain_code = bpy.props.StringProperty(
        name="Pairing code", subtype="PASSWORD", options={"SKIP_SAVE"}
    )
    for cls in classes:
        bpy.utils.register_class(cls)


def unregister():
    _state.clear()
    if bpy.app.timers.is_registered(_tick):
        bpy.app.timers.unregister(_tick)
    for cls in reversed(classes):
        bpy.utils.unregister_class(cls)
    del bpy.types.WindowManager.bqtrain_code
