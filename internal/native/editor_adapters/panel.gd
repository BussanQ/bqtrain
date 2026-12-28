@tool
extends EditorPlugin

const SceneOps = preload("scene.gd")

var panel: HBoxContainer
var code: LineEdit
var status: Label
var toggle: Button
var client: HTTPRequest
var port := 0
var token := ""
var pending := false
var elapsed := 0.0
var reply := {}

func _enter_tree():
	panel = HBoxContainer.new()
	code = LineEdit.new()
	code.secret = true
	code.placeholder_text = "BQTrain pairing code"
	code.custom_minimum_size.x = 240
	toggle = Button.new()
	toggle.text = "Pair scene"
	toggle.pressed.connect(_pair)
	status = Label.new()
	status.text = "Pair to share the active 3D scene and allow edits"
	client = HTTPRequest.new()
	client.use_threads = true
	client.timeout = 4.0
	client.max_redirects = 0
	client.body_size_limit = 262144
	client.request_completed.connect(_received)
	for node in [code, toggle, status, client]:
		panel.add_child(node)
	add_control_to_bottom_panel(panel, "BQTrain")

func _exit_tree():
	token = ""
	if panel:
		client.cancel_request()
		remove_control_from_bottom_panel(panel)
		panel.queue_free()

func _stop():
	port = 0
	token = ""
	pending = false
	reply = {}
	client.cancel_request()
	code.editable = true
	toggle.text = "Pair scene"
	status.text = "Disconnected"

func _pair():
	if port != 0:
		_stop()
		return
	var parts := code.text.strip_edges().split("-", false, 1)
	code.text = ""
	if parts.size() != 2 or not parts[0].is_valid_int() or parts[1].length()!=48 or not parts[1].is_valid_hex_number():
		status.text = "Check pairing code"
		return
	port = parts[0].to_int()
	code.editable = false
	toggle.text = "Disconnect"
	status.text = "Connecting"
	_post("/pair", parts[1], {"editor":"godot"})

func _post(path: String, auth: String, payload: Dictionary):
	pending = true
	var headers := PackedStringArray(["Content-Type: application/json","Authorization: Bearer "+auth])
	var err := client.request("http://127.0.0.1:"+str(port)+path,headers,HTTPClient.METHOD_POST,JSON.stringify(payload))
	if err != OK:
		_stop()

func _process(delta):
	if token.is_empty() or pending:
		return
	elapsed += delta
	if elapsed < 0.28 and reply.is_empty():
		return
	elapsed = 0.0
	var root := EditorInterface.get_edited_scene_root()
	var body := {"scene":str(root.name) if root else "", "reply":reply}
	reply = {}
	var view := EditorInterface.get_editor_viewport_3d(0)
	if root and view and DisplayServer.get_name()!="headless":
		var frame := view.get_texture().get_image()
		if frame and not frame.is_empty():
			var factor := 1100.0 / maxi(frame.get_width(),frame.get_height())
			if factor < 1.0:
				frame.resize(maxi(1,int(frame.get_width()*factor)),maxi(1,int(frame.get_height()*factor)))
			body["frame"] = Marshalls.raw_to_base64(frame.save_jpg_to_buffer(0.8))
	_post("/tick",token,body)

func _received(result: int, http_status: int, _headers: PackedStringArray, body: PackedByteArray):
	pending = false
	if result != HTTPRequest.RESULT_SUCCESS or http_status != 200:
		_stop()
		return
	var response = JSON.parse_string(body.get_string_from_utf8())
	if typeof(response) != TYPE_DICTIONARY:
		_stop()
		return
	if response.has("token"):
		token = response.token
		status.text = "Sharing active 3D scene"
	if response.has("command"):
		var op: Dictionary = response.command
		var value: Dictionary
		if op.method == "gesture":
			value = _gesture(op.arguments)
		else:
			value = SceneOps.operate(EditorInterface.get_edited_scene_root(), op.method, op.arguments, get_undo_redo())
		if value.has("error"):
			reply = {"id":op.id,"error":value.error}
		else:
			reply = {"id":op.id,"result":value}

func _gesture(args: Dictionary) -> Dictionary:
	var view := EditorInterface.get_editor_viewport_3d(0)
	if not view:
		return {"error":"Missing 3D viewport"}
	var camera := view.get_camera_3d()
	if not camera:
		return {"error":"Missing 3D camera"}
	var delta := Vector3(-args.dx, args.dy, 0.0)
	match args.kind:
		"orbit":
			camera.rotate_y(-args.dx*2.5)
			camera.rotate_object_local(Vector3.RIGHT,-args.dy*2.5)
		"pan": camera.translate_object_local(delta*8.0)
		"zoom": camera.translate_object_local(Vector3(0,0,args.dy*5.0))
		"focus":
			var selected := EditorInterface.get_selection().get_selected_nodes()
			if not selected.is_empty() and selected[0] is Node3D:
				camera.look_at(selected[0].global_position)
	return {"ok":true}
