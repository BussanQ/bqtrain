package native

import (
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"

	"bqtrain/internal/hostenv"
)

const cosmosBase = "inference/video/cosmos-guardrail"

var cosmosAddon = mediaAddon{
	id:      "cosmos-guardrail",
	imports: "from cosmos_guardrail import CosmosSafetyChecker;from diffusers import Cosmos3OmniPipeline",
	wheels: strings.Fields(
		"cosmos-guardrail==0.3.2 better-profanity==0.7.0 nltk==3.10.4 imageio==2.39.0 retinaface-py==0.0.2 opencv-python-headless==5.1.0.95 click==8.5.1 joblib==1.6.0 scikit-image==0.26.0 lazy-loader==0.6 networkx==3.7",
	),
}

type guardRepo struct {
	id, name string
	required []string
}

var guardRepos = []guardRepo{
	{
		"nv",
		"nvidia/Cosmos-1.0-Guardrail",
		[]string{
			"blocklist/custom/branding",
			"blocklist/nltk_data/corpora/wordnet.zip",
			"blocklist/exact_match/blocked",
			"face_blur_filter/Resnet50_Final.pth",
		},
	},
	{
		"text",
		"Qwen/Qwen3Guard-Gen-0.6B",
		[]string{"model.safetensors", "config.json", "tokenizer.json", "tokenizer_config.json"},
	},
}

func (g guardRepo) files(x manifest) ([]string, error) {
	files := []string{}
	for _, f := range x.Siblings {
		if g.id == "nv" {
			if (strings.HasPrefix(f.Name, "blocklist/") && !strings.HasSuffix(f.Name, ".py")) ||
				f.Name == "face_blur_filter/Resnet50_Final.pth" {
				files = append(files, f.Name)
			}
		} else if slices.Contains(g.required, f.Name) || slices.Contains([]string{"merges.txt", "vocab.json", "generation_config.json", "chat_template.jinja"}, f.Name) {
			files = append(files, f.Name)
		}
	}
	for _, key := range g.required {
		if !slices.Contains(files, key) {
			return nil, errors.New("仓库缺少安全检查组件")
		}
	}
	slices.Sort(files)
	return files, nil
}
func (g guardRepo) ready(s *Service) bool {
	base := join(s.cache(), "models--"+strings.ReplaceAll(g.name, "/", "--"))
	b, e := os.ReadFile(join(base, "refs", "main"))
	rev := strings.TrimSpace(string(b))
	if e != nil || !revision.MatchString(rev) {
		return false
	}
	for _, key := range g.required {
		if !nonemptyWeight(join(base, "snapshots", rev, key)) {
			return false
		}
	}
	return true
}
func (s *Service) cosmosStatus() M {
	installed := cosmosAddon.installed(s)
	models := []M{}
	ready := installed
	for _, g := range guardRepos {
		cached := g.ready(s)
		ready = ready && cached
		models = append(models, M{"id": g.id, "repo": g.name, "downloaded": cached})
	}
	s.media.mu.Lock()
	defer s.media.mu.Unlock()
	return M{
		"version":     "0.3.2",
		"can_install": s.TrainingPython() != "" && hostenv.CanInstall(),
		"installed":   installed,
		"ready":       ready,
		"models":      models,
		"busy":        s.media.running["cosmos-guard"] != nil,
		"wheels":      cosmosAddon.wheels,
	}
}
func (s *Service) cosmosGuard(r *http.Request, p string, m M) (M, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	if p == cosmosBase && r.Method == "GET" {
		return s.cosmosStatus(), nil
	}
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	if p == cosmosBase+"/cancel" {
		s.media.mu.Lock()
		stop := s.media.running["cosmos-guard"]
		s.media.mu.Unlock()
		if stop != nil {
			stop()
		}
		return M{"cancelled": stop != nil}, nil
	}
	ctx, end, e := s.mediaTask(r.Context(), "cosmos-guard", "")
	if e != nil {
		return nil, e
	}
	defer end()
	if p == cosmosBase+"/install" {
		if m["confirmed"] != true || m["version"] != "0.3.2" {
			return nil, errors.New("请确认安全检查组件版本")
		}
		if e = cosmosAddon.install(ctx, s); e != nil {
			return nil, e
		}
		return M{"installed": true}, nil
	}
	if p != cosmosBase+"/plan" && p != cosmosBase+"/download" {
		return nil, errMediaRoute
	}
	for _, g := range guardRepos {
		if g.id != m["id"] {
			continue
		}
		o, e := s.modelOrigin(r.WithContext(ctx), g.name, "huggingface")
		if e != nil {
			return nil, e
		}
		x, e := o.manifest(ctx)
		if e != nil {
			return nil, e
		}
		names, e := g.files(x)
		if e != nil {
			return nil, e
		}
		scope := "@cosmos-" + g.id
		files, e := x.plan(scope, "", names)
		if e != nil {
			return nil, e
		}
		plan := M{
			"id":       g.id,
			"revision": x.SHA,
			"bytes":    planSize(files),
			"repo":     g.name,
			"source":   o.source,
			"files":    names,
		}
		if p == cosmosBase+"/plan" {
			return plan, nil
		}
		if m["confirmed"] != true || m["revision"] != x.SHA || m["source"] != o.source ||
			encode(names) != encode(m["files"]) ||
			num(m, "bytes") != int(planSize(files)) {
			return nil, errors.New("下载清单变更，请重新确认")
		}
		d, shared, e := s.startDownload(o, g.name, scope, "", "", "media", "", x.SHA, names)
		if e != nil {
			return nil, e
		}
		if e = s.awaitMedia(ctx, &mediaLoad{}, d, shared); e != nil {
			return nil, e
		}
		if !g.ready(s) {
			return nil, errors.New("模型缓存不完整，请检查已下载文件")
		}
		return M{"ready": true}, nil
	}
	return nil, errMediaRoute
}
