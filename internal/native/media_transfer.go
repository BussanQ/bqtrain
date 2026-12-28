package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
)

const transferRepo = "nvidia/Cosmos3-Nano"

func (s *Service) canEncodeRestyle() bool {
	return mediaBinary("ffprobe") != "" && mediaBinary("ffmpeg") != "" || s.TrainingPython() != ""
}
func (s *Service) transferModel() mediaModel {
	current := s.selectedMedia("video")
	if current.family == "cosmos3-nano" && current.exe == "diffusers" {
		return current
	}
	if path := s.cachedPipeline(transferRepo); path != "" {
		return mediaModel{exe: "diffusers", id: transferRepo, path: path, family: "cosmos3-nano", memory: "balanced"}
	}
	return mediaModel{}
}
func (s *Service) restyleStatus(r *http.Request, out M) {
	local := s.owner() && s.member == nil && !location(r.Context()).Remote && s.TrainingPython() != ""
	out["local"] = local
	if !local {
		return
	}
	pipeline := s.transferModel()
	out["local_weights"] = pipeline.id != ""
	out["guard_ready"] = s.cosmosStatus()["ready"]
	out["can_setup"] = pipeline.id == ""
	progress := s.mediaProgress("restyle")
	if progress["phase"] != "ready" && progress["phase"] != "error" {
		out["setup"] = M{
			"active":      true,
			"phase":       "download",
			"bytes_done":  progress["downloaded_bytes"],
			"bytes_total": progress["expected_bytes"],
		}
	}
}
func (s *Service) readyTransfer(r *http.Request) (mediaModel, error) {
	if s.member != nil || location(r.Context()).Remote || !s.owner() {
		return mediaModel{}, noAccess
	}
	model := s.transferModel()
	if model.id == "" || !nonemptyWeight(join(model.path, "modular_model_index.json")) {
		return mediaModel{}, errors.New("请先准备 Cosmos 3 Nano 管线")
	}
	if s.cosmosStatus()["ready"] != true {
		return mediaModel{}, errors.New("请先完成 Cosmos 安全检查组件配置")
	}
	size, e := localPipelineSize(model.path)
	if e != nil {
		return mediaModel{}, e
	}
	if e = s.checkMediaMemory(r, size, M{"memory_mode": model.memory, "gpu_ids": model.tuning["gpu_ids"]}); e != nil {
		return mediaModel{}, e
	}
	return model, nil
}
func (s *Service) transferSetup(r *http.Request, path string, m M) (M, error) {
	if r.Method != "POST" || s.member != nil || location(r.Context()).Remote || !s.owner() {
		return nil, noAccess
	}
	h := &s.media
	if path == "restyle/setup/cancel" {
		h.mu.Lock()
		defer h.mu.Unlock()
		if job := h.loads["restyle"]; job != nil {
			job.cancel()
			return M{"cancelled": true}, nil
		}
		return M{"cancelled": false}, nil
	}
	opts := M{"model_path": transferRepo, "engine": "diffusers", "memory_mode": "balanced"}
	if path == "restyle/setup/plan" {
		return s.mediaPlan(r, "video", opts)
	}
	if path != "restyle/setup" || m["confirmed"] != true {
		return nil, errors.New("请先确认模型下载范围")
	}
	for _, key := range []string{"revision", "hub_source", "download_files"} {
		opts[key] = m[key]
	}
	opts["download"] = true
	ctx, end, e := s.mediaTask(r.Context(), "restyle-setup", "")
	if e != nil {
		return nil, e
	}
	defer end()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	job := &mediaLoad{token: randomID(), cancel: cancel}
	h.mu.Lock()
	h.loads["restyle"] = job
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.loads, "restyle"); h.mu.Unlock() }()
	var model mediaModel
	if _, e = s.pipelinePlan(r.WithContext(ctx), "video", opts, job, &model); e != nil {
		return nil, e
	}
	return M{"ready": true}, nil
}

func (s *Service) renderTransfer(ctx context.Context, src *restyleSource, meta M, update func(M)) error {
	model := src.pipeline
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	release, e := s.compute.reserve(ctx, "video", true, true, cancel)
	if e != nil {
		return e
	}
	defer release()
	update(M{"phase": "loading"})
	prompt := strings.TrimSpace(str(meta, "prompt"))
	if !json.Valid([]byte(prompt)) || !strings.HasPrefix(prompt, "{") {
		prompt = encode(M{"caption": prompt})
	}
	cfg := M{
		"model_family": model.family,
		"base_model":   model.path,
		"_guardrail":   cosmosAddon.path(s),
		"gpu_ids":      model.tuning["gpu_ids"],
		"memory_mode":  model.memory,
		"width":        restyleWidth,
		"height":       restyleHeight,
		"num_frames":   len(src.files),
		"fps":          restyleFPS,
		"prompt":       prompt,
		"seed":         meta["seed"],
		"folder":       src.dir,
	}
	if len(list(cfg["gpu_ids"])) > 1 {
		return errors.New("风格迁移请在视频模型设置中选择单张卡")
	}
	result, e := s.runWorker(ctx, "transfer", cfg, nil, func(progress M) error { update(progress); return nil })
	if e != nil {
		return e
	}
	if num(result, "num_frames") != len(src.files) {
		return errors.New("风格迁移结果帧数不符")
	}
	if st, e := os.Stat(join(src.dir, "output.mp4")); e != nil || st.Size() == 0 || st.Size() > mediaVideoMax {
		return errMediaSize
	}
	meta["steps"], meta["guidance"] = 35, 3
	return nil
}
