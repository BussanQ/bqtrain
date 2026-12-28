// Place in Assets/Editor. Only the explicit, in-memory pairing controls this window.
#if UNITY_EDITOR
using System;
using System.Collections.Generic;
using System.Text;
using System.Text.RegularExpressions;
using UnityEditor;
using UnityEngine;
using UnityEngine.Networking;
using UnityEngine.SceneManagement;

public sealed class BQTrainWindow : EditorWindow
{
    [Serializable] class MeshSpec
    {
        public string name, kind, color;
        public float[] position, rotation_degrees, scale;
    }
    [Serializable] class Arguments { public string kind; public float dx, dy; public MeshSpec[] objects; }
    [Serializable] class Command { public string id, method; public Arguments arguments; }
    [Serializable] class Poll { public string token; public Command command; }
    [Serializable] class Result { public MeshSpec[] objects; public string[] changed; }
    [Serializable] class Reply { public string id, error; public Result result; }
    [Serializable] class Packet { public string scene, frame; public Reply reply; }
    [NonSerialized] string input = "", address, token;
    [NonSerialized] UnityWebRequest request;
    [NonSerialized] Reply reply;
    [NonSerialized] double nextTick;

    [MenuItem("Window/BQTrain")]
    static void ShowPanel() { GetWindow<BQTrainWindow>("BQTrain"); }

    void OnGUI()
    {
        if (String.IsNullOrEmpty(address))
        {
            EditorGUILayout.HelpBox("Pair to share the active scene camera and allow edits in this scene.", MessageType.Info);
            input = EditorGUILayout.PasswordField("Pairing code", input ?? "");
            if (GUILayout.Button("Pair scene") && Regex.IsMatch(input, @"^\d{1,5}-[a-f0-9]{48}$"))
            {
                string[] parts = input.Split('-');
                input = "";
                address = "http://127.0.0.1:" + parts[0];
                Post("/pair", parts[1], "{\"editor\":\"unity\"}");
            }
        }
        else
        {
            GUILayout.Label(token == null ? "Pairing..." : "Sharing active scene");
            if (GUILayout.Button("Disconnect")) Disconnect();
        }
    }

    void OnDisable() { Disconnect(); }

    void Disconnect()
    {
        if (request != null) { request.Abort(); request.Dispose(); }
        request = null;
        input = "";
        address = token = null;
        reply = null;
        Repaint();
    }

    void Post(string path, string key, string body)
    {
        request = new UnityWebRequest(address + path, "POST");
        request.redirectLimit = 0;
        request.timeout = 4;
        request.uploadHandler = new UploadHandlerRaw(Encoding.UTF8.GetBytes(body));
        request.downloadHandler = new DownloadHandlerBuffer();
        request.SetRequestHeader("Content-Type", "application/json");
        request.SetRequestHeader("Authorization", "Bearer " + key);
        request.SendWebRequest();
    }

    void Update()
    {
        if (String.IsNullOrEmpty(address)) return;
        if (EditorApplication.isPlayingOrWillChangePlaymode) { Disconnect(); return; }
        if (request != null)
        {
            if (!request.isDone) return;
            if (request.responseCode != 200 || request.downloadedBytes > 262144) { Disconnect(); return; }
            Poll value;
            try { value = JsonUtility.FromJson<Poll>(request.downloadHandler.text); }
            catch { Disconnect(); return; }
            request.Dispose();
            request = null;
            if (!String.IsNullOrEmpty(value.token)) { token = value.token; Repaint(); }
            if (value.command != null && !String.IsNullOrEmpty(value.command.id))
            {
                reply = new Reply { id = value.command.id };
                try { reply.result = Apply(value.command); }
                catch { reply.error = "scene"; }
            }
        }
        if (String.IsNullOrEmpty(token) || reply == null && EditorApplication.timeSinceStartup < nextTick) return;
        var packet = new Packet { scene = SceneManager.GetActiveScene().name, reply = reply };
        try { packet.frame = Frame(); } catch { packet.frame = ""; }
        Post("/tick", token, JsonUtility.ToJson(packet));
        reply = null;
        nextTick = EditorApplication.timeSinceStartup + 0.35;
    }

    static string Frame()
    {
        SceneView view = SceneView.lastActiveSceneView;
        if (view == null || view.camera == null) return "";
        const int width = 960;
        int height = Mathf.Clamp(Mathf.RoundToInt(width / Mathf.Max(0.1f, view.camera.aspect)), 240, 960);
        var previous = RenderTexture.active;
        var target = RenderTexture.GetTemporary(width, height, 24);
        var image = new Texture2D(width, height, TextureFormat.RGB24, false);
        var copy = new GameObject("BQTrain frame") { hideFlags = HideFlags.HideAndDontSave };
        try
        {
            var camera = copy.AddComponent<Camera>();
            camera.CopyFrom(view.camera);
            camera.transform.SetPositionAndRotation(view.camera.transform.position, view.camera.transform.rotation);
            camera.enabled = false;
            camera.targetTexture = target;
            camera.Render();
            RenderTexture.active = target;
            image.ReadPixels(new Rect(0, 0, width, height), 0, 0);
            image.Apply();
            return Convert.ToBase64String(image.EncodeToJPG(82));
        }
        finally
        {
            RenderTexture.active = previous;
            DestroyImmediate(copy);
            DestroyImmediate(image);
            RenderTexture.ReleaseTemporary(target);
        }
    }

    static Vector3 Vec(float[] a) { return new Vector3(a[0], a[1], a[2]); }
    static float[] Array3(Vector3 v) { return new float[]{v.x, v.y, v.z}; }

    static Result Apply(Command op)
    {
        Arguments a = op.arguments;
        var scene = SceneManager.GetActiveScene();
        if (!scene.IsValid() || !scene.isLoaded) throw new InvalidOperationException();
        if (op.method == "gesture")
        {
            SceneView v = SceneView.lastActiveSceneView;
            if (v == null) throw new InvalidOperationException();
            if (a.kind == "orbit") v.rotation *= Quaternion.Euler(a.dy*180f, -a.dx*180f, 0);
            if (a.kind == "pan") v.pivot += v.rotation * new Vector3(-a.dx, a.dy, 0)*v.size*2f;
            if (a.kind == "zoom") v.size = Mathf.Clamp(v.size*Mathf.Exp(a.dy), 0.01f, 10000f);
            if (a.kind == "focus") v.FrameSelected();
            v.Repaint();
            return new Result();
        }
        var objects = new Dictionary<string,GameObject>();
        var rows = new List<MeshSpec>();
        foreach (var obj in scene.GetRootGameObjects())
        {
            if (obj.hideFlags != HideFlags.None) continue;
            objects[obj.name] = objects.ContainsKey(obj.name) ? null : obj;
            if (rows.Count < 240)
                rows.Add(new MeshSpec {name = obj.name, position = Array3(obj.transform.position),
                    scale = Array3(obj.transform.localScale), rotation_degrees = Array3(obj.transform.eulerAngles)});
        }
        if (op.method == "get_scene") return new Result {objects = rows.ToArray()};
        bool add = op.method == "add_meshes";
        if (!add && op.method != "update_meshes") throw new InvalidOperationException();
        var kinds = new Dictionary<string,PrimitiveType> {
            {"cube",PrimitiveType.Cube},{"cylinder",PrimitiveType.Cylinder},
            {"sphere",PrimitiveType.Sphere},{"capsule",PrimitiveType.Capsule}
        };
        foreach (var row in a.objects)
            if (add ? objects.ContainsKey(row.name) || !kinds.ContainsKey(row.kind) :
                !objects.ContainsKey(row.name) || objects[row.name] == null || objects[row.name].GetComponent<MeshRenderer>() == null)
                throw new InvalidOperationException();
        var changed = new List<string>();
        Undo.IncrementCurrentGroup();
        int group = Undo.GetCurrentGroup();
        Undo.SetCurrentGroupName("BQTrain");
        try
        {
            foreach (var row in a.objects)
            {
                var obj = add ? GameObject.CreatePrimitive(kinds[row.kind]) : objects[row.name];
                if (add) { obj.name = row.name; Undo.RegisterCreatedObjectUndo(obj,"BQTrain"); }
                var tr = obj.transform;
                Undo.RecordObject(tr,"BQTrain");
                if (row.position?.Length == 3) tr.position = Vec(row.position);
                if (row.scale?.Length == 3) tr.localScale = Vec(row.scale);
                if (row.rotation_degrees?.Length == 3) tr.eulerAngles = Vec(row.rotation_degrees);
                if (!String.IsNullOrEmpty(row.color) && ColorUtility.TryParseHtmlString(row.color,out Color color))
                {
                    var renderer = obj.GetComponent<MeshRenderer>();
                    Undo.RecordObject(renderer,"BQTrain");
                    var material = new Material(renderer.sharedMaterial) { color = color };
                    Undo.RegisterCreatedObjectUndo(material,"BQTrain");
                    renderer.sharedMaterial = material;
                }
                changed.Add(row.name);
            }
            Undo.CollapseUndoOperations(group);
        }
        catch { Undo.RevertAllDownToGroup(group); throw; }
        SceneView.RepaintAll();
        return new Result {changed = changed.ToArray()};
    }
}
#endif
