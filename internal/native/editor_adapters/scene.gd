@tool
extends RefCounted

static func vector(value: Array) -> Vector3:
	return Vector3(value[0], value[1], value[2])

static func array3(v: Vector3) -> Array:
	return [v.x, v.y, v.z]

static func primitive(kind: String) -> Mesh:
	match kind:
		"cube": return BoxMesh.new()
		"sphere": return SphereMesh.new()
		"cylinder": return CylinderMesh.new()
		"torus": return TorusMesh.new()
		"cone":
			var mesh := CylinderMesh.new()
			mesh.top_radius = 0.0
			return mesh
	return null

static func operate(root: Node, method: String, args: Dictionary, undo = null) -> Dictionary:
	if not root is Node3D:
		return {"error":"Select a 3D scene"}
	if method == "get_scene":
		var summary := []
		for node in root.get_children():
			if node is Node3D:
				summary.append({"name":node.name,"position":array3(node.position),"type":node.get_class(),"scale":array3(node.scale),"rotation_degrees":array3(node.rotation_degrees)})
			if summary.size() >= 240:
				break
		return {"scene":root.name,"objects":summary,"count":root.get_child_count()}
	var add := method == "add_meshes"
	if not add and method != "update_meshes":
		return {"error":"Unsupported operation"}
	var refs := {}
	for child in root.get_children():
		refs[str(child.name)] = child
	var batch := []
	for row in args.get("objects", []):
		var key := str(row["name"])
		if key != key.validate_node_name() or key.is_empty():
			return {"error":"Invalid node name"}
		var mesh: MeshInstance3D
		if add:
			if refs.has(key):
				return {"error":"Duplicate name"}
			var primitive_mesh := primitive(row["kind"])
			if not primitive_mesh:
				return {"error":"Unknown primitive"}
			mesh = MeshInstance3D.new()
			mesh.mesh = primitive_mesh
			mesh.name = key
		else:
			mesh = refs.get(key) as MeshInstance3D
			if not mesh:
				return {"error":"Unknown mesh"}
		var changes := {}
		for prop in ["position","rotation_degrees","scale"]:
			if row.has(prop):
				changes[prop] = vector(row[prop])
		if row.has("color"):
			var paint := StandardMaterial3D.new()
			paint.albedo_color = Color(row.color)
			changes["material_override"] = paint
		batch.append([mesh, changes])
	var names := []
	if undo:
		undo.create_action("BQTrain", UndoRedo.MERGE_DISABLE, root)
	for entry in batch:
		var node: MeshInstance3D = entry[0]
		names.append(str(node.name))
		if add:
			if undo:
				undo.add_do_method(root,"add_child",node)
				undo.add_do_method(node,"set_owner",root)
				undo.add_do_reference(node)
				undo.add_undo_method(root,"remove_child",node)
			else:
				root.add_child(node)
				node.owner = root
		for prop in entry[1]:
			if undo:
				undo.add_do_property(node, prop, entry[1][prop])
				if not add:
					undo.add_undo_property(node, prop, node.get(prop))
			else:
				node.set(prop, entry[1][prop])
	if undo:
		undo.commit_action()
	return {"changed":names}
