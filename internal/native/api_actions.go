package native

import (
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func inferenceOnly(name string) bool {
	switch name {
	case "list_models", "generate_text", "embed_text", "system_one":
		return true
	}
	return false
}

func operationTools() []inferenceTool {
	object := M{"type": "object"}
	text := M{"type": "string", "minLength": 1}
	job := M{
		"type": "string",
		"enum": []string{
			"train",
			"diffusion",
			"export",
			"image",
			"video",
			"audio",
			"recipe",
			"download",
			"dataset",
			"compute",
		},
	}
	config := func(name, description string) inferenceTool {
		return inferenceTool{
			name,
			description,
			"action",
			M{
				"config": M{
					"type":        "object",
					"description": "BQTrain operation parameters. No credentials or authorization flags.",
				},
			},
			[]string{"config"},
		}
	}
	return []inferenceTool{
		{
			"system_one",
			"Answer named choice, score and noul questions with an authorized decision model.",
			"/v1/systemone",
			M{"model": text, "state": M{}, "questions": object},
			[]string{"model", "state", "questions"},
		},
		{"workbench_status", "Read compute queue, available memory and loaded workers.", "action", M{}, []string{}},
		config(
			"load_model",
			"Load an installed model. Set config.model_path and optionally gguf_variant, engine and max_seq_length.",
		),
		{"unload_model", "Unload an idle model by model path or ID.", "action", M{"model": text}, []string{"model"}},
		config("plan_load", "Estimate memory for a checkpoint using model_path and optional context/sampling settings."),
		config("download_model", "Download a Hub repo_id and optional gguf_variant or files to the default cache."),
		config("generate_image", "Queue an image from prompt and generation settings using the selected image model."),
		config("generate_audio", "Generate a saved audio clip. Set workflow, text, voice and model."),
		config("transcribe", "Transcribe an uploaded audio source. Set source.input_id or source.clip_id and model."),
		config("analyze_audio", "Get signal statistics for input_id, clip_id or voice_id."),
		config("generate_video", "Queue video generation with the selected video model, prompt and generation settings."),
		config("run_recipe", "Run a BQTrain recipe. Set recipe and run (rows, execution_type and run_config)."),
		{
			"get_job",
			"Inspect a job or its current queue by kind.",
			"action",
			M{"kind": job, "id": text, "variant": text},
			[]string{"kind"},
		},
		{"datasets", "List local datasets or cached datasets.", "action", M{"cached": M{"type": "boolean"}}, []string{}},
		config(
			"start_training",
			"Start a validated training configuration. Use model_name or base_model, dataset and training parameters.",
		),
		{
			"list_training_runs",
			"List the latest text or diffusion training jobs.",
			"action",
			M{"media": M{"type": "boolean"}, "limit": M{"type": "integer", "minimum": 1, "maximum": 100}},
			[]string{},
		},
		config(
			"export_model",
			"Export local artifacts. Supply load.checkpoint_path and merged, lora or gguf with relative save_directory.",
		),
		{
			"list_media",
			"List the local media library by type.",
			"action",
			M{"kind": M{"type": "string", "enum": []string{"image", "audio", "video", "transcript", "input"}}},
			[]string{"kind"},
		},
		{"voices", "List saved or system voices.", "action", M{"system": M{"type": "boolean"}}, []string{}},
		{
			"cancel",
			"Cancel a job by kind, id and (for downloads) generation.",
			"action",
			M{"kind": job, "id": text, "variant": text, "generation": M{"type": "integer"}},
			[]string{"kind", "id"},
		},
	}
}

// No public tool accepts an arbitrary endpoint, shell command, user approval,
// environment credential, or an implicit upload. Reuse the native validators
// after selecting a finite operation from the published capability set.
func safeActionInput(input any) bool {
	switch v := input.(type) {
	case M:
		for k, part := range v {
			key := strings.ToLower(strings.ReplaceAll(k, "_", ""))
			switch key {
			case "trustremotecode", "bypasspermissions", "pushtohub", "authorizetools", "useiamrole", "enablewandb", "enabletensorboard":
				if part != nil && part != false {
					return false
				}
			case "hf_token", "hftoken", "wandbtoken", "apikey", "accesskeyid", "secretaccesskey", "approvedremotecodefingerprint", "llamaextraargs", "s3config", "downloaddir", "updatecachepath", "releasemodels", "nativepathlease":
				if part != nil && part != "" {
					return false
				}
			}
			if !safeActionInput(part) {
				return false
			}
		}
	case []any:
		for _, item := range v {
			if !safeActionInput(item) {
				return false
			}
		}
	}
	return true
}

func (s *Service) controlTool(r *http.Request, name string, args M) (string, bool) {
	m := obj(args["config"])
	if !safeActionInput(m) {
		return "该工具不接受外部凭据、发布选项或预先授予的执行权限", true
	}
	req := r.Clone(r.Context())
	req.Header = http.Header{"Content-Type": {"application/json"}}
	req.Method = http.MethodPost
	req.URL = &url.URL{}
	req.Body = http.NoBody
	req.ContentLength = int64(len(encode(m)))
	var path string
	kind, id := str(args, "kind"), str(args, "id")
	get := func(p string) { req.Method = "GET"; path = p }
	out := &capturedReply{header: make(http.Header)}
	switch name {
	case "workbench_status":
		return encode(s.resourcePlan(nil)), false
	case "plan_load", "load_model":
		if str(m, "model_path") == "" {
			return "缺少 model_path", true
		}
		path = "inference/estimate-memory"
		if name == "load_model" {
			path = "inference/load"
			m["task_local_only"] = true
		}
	case "unload_model":
		path = "inference/unload"
		m = M{"model_path": str(args, "model")}
	case "download_model":
		path = "hub/download"
	case "generate_image":
		path = "inference/images/queue"
	case "generate_video":
		path = "inference/video/queue"
	case "generate_audio":
		path = "inference/audio/run"
	case "transcribe":
		path = "inference/audio/transcribe/source"
	case "analyze_audio":
		path = "inference/audio/analyze"
	case "run_recipe":
		path = "data-recipe/jobs"
	case "datasets":
		get("hub/datasets/local")
		if args["cached"] == true {
			get("hub/datasets/cached")
		}
	case "start_training":
		path = "train/start"
		if str(m, "base_model") != "" && str(m, "model_family") != "" {
			path = "train/diffusion/start"
		}
	case "list_training_runs":
		get("train/runs")
		if args["media"] == true {
			get("train/diffusion/runs")
		}
		limit := num(args, "limit")
		if limit <= 0 || limit > 100 {
			limit = 30
		}
		req.URL.RawQuery = "limit=" + strconv.Itoa(limit)
	case "export_model":
		path = "export/run"
		if !filepath.IsAbs(str(obj(m["load"]), "checkpoint_path")) {
			return "请指定本机检查点", true
		}
		for _, raw := range append(slices.Clone(list(m["merged"])), m["lora"], m["gguf"]) {
			item := obj(raw)
			if len(item) == 0 {
				continue
			}
			if !filepath.IsLocal(str(item, "save_directory")) {
				return "导出只能写入工作区中的新目录", true
			}
		}
	case "list_media", "voices":
		if name == "voices" {
			kind = "voice"
			if args["system"] == true {
				get("inference/audio/system-voices")
				break
			}
		} else if !slices.Contains([]string{"image", "video", "audio", "transcript", "input"}, kind) {
			return "无效的媒体类型", true
		}
		req.Method = "GET"
		value, err := s.mediaCollection(out, req, kind, "", M{})
		return toolOutput(value, err, out)
	case "get_job", "cancel":
		cancel := name == "cancel"
		if cancel && id == "" {
			return "需要指定任务 ID", true
		}
		switch kind {
		case "train", "diffusion":
			prefix := "train/"
			if kind == "diffusion" {
				prefix += "diffusion/"
			}
			if cancel {
				path = prefix + "stop"
				m = M{"expected_job_id": id}
			} else if id != "" && jobKey.MatchString(id) {
				get(prefix + "runs/" + id)
			} else {
				get(prefix + "status")
			}
		case "export":
			if cancel {
				path = "export/cancel"
				m = M{"expected_op_id": id}
			} else {
				get("export/status")
			}
		case "recipe":
			if !recipeID(id) {
				return "需要配方任务 ID", true
			}
			if cancel {
				path = "data-recipe/jobs/" + id + "/cancel"
			} else {
				get("data-recipe/jobs/" + id + "/status")
			}
		case "image", "video":
			prefix := "inference/video/"
			if kind == "image" {
				prefix = "inference/images/"
			}
			if cancel {
				if !mediaID.MatchString(id) {
					return "无效任务 ID", true
				}
				path = prefix + "queue/" + id + "/cancel"
			} else if id != "" {
				get(prefix + "generate-progress")
				req.URL.RawQuery = url.Values{"cancel_id": {id}}.Encode()
			} else {
				get(prefix + "queue")
			}
		case "audio":
			if cancel {
				path = "inference/audio/cancel"
				m = M{"cancel_id": id}
			} else {
				get("inference/audio/status")
			}
		case "compute":
			if cancel {
				path = "resources/cancel"
				m = M{"id": id}
			} else {
				get("resources")
			}
		case "download", "dataset":
			prefix := "hub/"
			if kind == "dataset" {
				prefix += "datasets/"
			}
			if cancel {
				path = prefix + "download/cancel"
				m = M{"repo_id": id, "generation": args["generation"], "gguf_variant": str(args, "variant")}
			} else if id != "" {
				get(prefix + "download-status")
				req.URL.RawQuery = url.Values{"repo_id": {id}, "gguf_variant": {str(args, "variant")}}.Encode()
			} else {
				get(prefix + "active-downloads")
			}
		default:
			return "未知任务类型", true
		}
	default:
		return "未发布此工具", true
	}
	if path == "" || !s.owner() {
		return "工作区不可用", true
	}
	req.URL.Path = "/api/" + path
	req.RequestURI = req.URL.RequestURI()
	value, err := s.route(out, req, path, m)
	return toolOutput(value, err, out)
}
func toolOutput(value any, err error, out *capturedReply) (string, bool) {
	if errors.Is(err, sent) {
		return out.String(), out.status >= 400
	}
	if err != nil {
		return err.Error(), true
	}
	data := encode(value)
	if len(data) > 4<<20 {
		return "返回数据超过 4 MiB，请缩小查询范围", true
	}
	return data, false
}
