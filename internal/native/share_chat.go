package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"path/filepath"
	"time"
)

// Publishing may activate a local checkpoint. Anonymous requests may never
// trigger a download, switch the selected checkpoint, or reactivate a worker.
func (s *Service) previewModel(r *http.Request, record M, checkpoint bool) (string, error) {
	if record["diffusion"] == true || !ownsTrainingOutput(record) {
		return "", errors.New("只可分享当前工作区生成的文本模型")
	}
	checkTrainingFiles(record)
	dir := str(record, "artifact_path")
	if checkpoint {
		dir = str(record, "checkpoint_path")
		if filepath.Dir(dir) != str(record, "output_dir") || !checkpointReady(dir) {
			return "", errors.New("检查点不可用")
		}
	}
	if dir == "" {
		return "", errors.New("训练权重不可用")
	}
	loaded := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		if srv := s.resident(dir); srv != nil && srv.file == dir {
			return srv.publicID()
		}
		return ""
	}
	if id := loaded(); id != "" {
		return id, nil
	}
	v, found := checkpointWeight(dir, "custom", "", "")
	if !found || v.partial {
		return "", errors.New("模型文件不完整，请先在模型库加载")
	}
	info, _ := v.metadata()
	engine := chooseEngine(v, info, M{}, s.defaultEngine()).Engine
	if engine != "mlx-lm" && engine != "transformers" || !v.supportsTextEngine(engine) {
		return "", errors.New("此训练结果尚不支持文本对话预览")
	}
	options := M{
		"engine":          engine,
		"alongside":       true,
		"require_idle":    true,
		"n_parallel":      1,
		"max_seq_length":  2048,
		"task_local_only": true,
	}
	if _, e := s.loadNative(r, dir, "", options, &v); e != nil {
		return "", e
	}
	id := loaded()
	if id == "" {
		return "", errors.New("未能启用训练预览")
	}
	return id, nil
}

var chatPreview = template.Must(template.New("trial").Parse(`<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>BQTrain · 模型试用</title>
<style>body{background:#f7faf8;color:#152821;font:16px system-ui;max-width:46rem;margin:auto;padding:1rem}header{font-weight:650;color:#116951;padding:16px 0}small{color:#566860}p{padding:16px;border-radius:14px;background:white;white-space:pre-wrap;overflow-wrap:anywhere}.user{background:#e1f1e8;margin-left:10%}form{padding:14px 0;position:sticky;bottom:0;display:flex;gap:12px;background:#f7faf8}button,input{padding:12px;font:inherit;border-radius:10px;border:1px solid #dbe3dd}input{flex:1;min-width:0}button{background:#116951;color:white}button:disabled{opacity:.55}</style>
<header>BQTrain · 模型试用</header><small>只支持文字。请勿输入敏感信息。刷新页面将清空本次对话。</small>
<main aria-live="polite"></main><form><input autofocus maxlength="4096" placeholder="输入问题" required autocomplete="off"><button>发送</button></form>
<script nonce="{{.}}">const main=document.querySelector('main'),input=document.querySelector('input'),btn=document.querySelector('button'),messages=[];
function add(role,text){const p=document.createElement('p');p.textContent=text;p.className=role;main.append(p);p.scrollIntoView({block:'center'});return p}
document.querySelector('form').onsubmit=async e=>{e.preventDefault();const q=input.value.trim();if(!q||btn.disabled)return;btn.disabled=true;input.value='';add('user',q);const p=add('assistant','正在生成…');const turn={role:'user',content:q};
try{const r=await fetch(location.pathname+'/v1/chat/completions',{method:'POST',credentials:'omit',headers:{'Content-Type':'application/json'},body:JSON.stringify({model:'preview',messages:messages.slice(-12).concat(turn),max_tokens:512})});if(!r.ok)throw Error();const v=await r.json(),text=v.choices[0].message.content;p.textContent=text;messages.push(turn,{role:'assistant',content:text})}
catch{p.textContent='生成失败，请检查模型是否仍在服务或链接是否已失效。'}finally{btn.disabled=false;input.focus()}}</script></html>`))

func (s *Service) modelPreview(w http.ResponseWriter, r *http.Request, model, path string) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
	switch {
	case path == "" && r.Method == "GET":
		nonce := randomID()
		w.Header().
			Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = chatPreview.Execute(w, nonce)
	case path == "v1/models" && r.Method == "GET":
		respond(w, 200, M{"object": "list", "data": []M{{"id": "preview", "object": "model", "owned_by": "bqtrain"}}})
	case path == "v1/chat/completions" && r.Method == "POST":
		var payload M
		raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
		if e != nil || json.Unmarshal(raw, &payload) != nil || str(payload, "model") != "preview" ||
			payload["tools"] != nil ||
			payload["tool_choice"] != nil ||
			payload["response_format"] != nil ||
			!validCompletion(payload) {
			apiError(w, 400, "invalid_request", "Text only")
			return
		}
		delete(payload, "user")
		delete(payload, "max_completion_tokens")
		maxTokens := num(payload, "max_tokens")
		if maxTokens < 1 || maxTokens > 1024 {
			maxTokens = 1024
		}
		payload["max_tokens"] = maxTokens
		payload["model"] = model
		r.URL.Path = "/v1/chat/completions"
		r.Body = io.NopCloser(bytes.NewBufferString(encode(payload)))
		select {
		case s.sharing.slots <- struct{}{}:
			defer func() { <-s.sharing.slots }()
		case <-r.Context().Done():
			return
		default:
			apiError(w, 429, "busy", "Preview busy")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		s.serveAPI(w, r.WithContext(ctx), apiGrant{key: []string{model}, preview: true})
	default:
		http.NotFound(w, r)
	}
}
