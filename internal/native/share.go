package native

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const sharingSchema = `
CREATE TABLE IF NOT EXISTS bq_previews(
 id TEXT PRIMARY KEY,digest BLOB NOT NULL UNIQUE,run TEXT NOT NULL REFERENCES bq_train_runs(id) ON DELETE CASCADE,
 sample TEXT NOT NULL,model TEXT NOT NULL,created INTEGER NOT NULL,expires INTEGER NOT NULL);
`

// A public preview is a revocable reference to one run's metrics or one sample.
// Do not include model IDs, filesystem paths, hyperparameters, prompts or errors.
func (s *Service) PreviewLinks(r *http.Request, m M, origin string) (M, error) {
	s.sharing.Lock()
	defer s.sharing.Unlock()
	enabled := s.get("bq_preview_sharing", false) == true
	switch r.Method {
	case "GET":
	case "PUT":
		flag, ok := m["enabled"].(bool)
		if !ok {
			return nil, noAccess
		}
		if !flag {
			if _, err := s.db.Exec("DELETE FROM bq_previews"); err != nil {
				return nil, err
			}
		}
		if err := s.set("bq_preview_sharing", flag); err != nil {
			return nil, err
		}
		enabled = flag
	case "POST":
		if !enabled {
			return nil, errors.New("请先在「远程与局域网」中启用预览分享")
		}
		if origin == "" {
			return nil, errors.New("请先启用网页服务或远程链接")
		}
		run, file := str(m, "run"), str(m, "sample")
		item, e := one(s.db, "SELECT record AS record_json,media FROM bq_train_runs WHERE id=?", run)
		if e != nil {
			return nil, errors.New("训练记录不存在")
		}
		if file != "" &&
			(num(item, "media") != 1 || !trainingSampleFile(file) || !slices.ContainsFunc(list(obj(item["record"])["samples"]), func(v any) bool { return obj(v)["path"] == file })) {
			return nil, errors.New("训练样张不可用")
		}
		hours := num(m, "hours")
		if hours < 1 || hours > 168 {
			return nil, errors.New("有效期需为 1 至 168 小时")
		}
		model := ""
		if m["mode"] == "chat" {
			if file != "" {
				return nil, noAccess
			}
			model, e = s.previewModel(r, obj(item["record"]), m["checkpoint"] == true)
			if e != nil {
				return nil, e
			}
		}
		token := randomID()
		digest := sha256.Sum256([]byte(token))
		id := randomID()
		until := time.Now().Add(time.Duration(hours) * time.Hour).UnixMilli()
		if _, e = s.db.Exec("INSERT INTO bq_previews VALUES(?,?,?,?,?,?,?)", id, digest[:], run, file, model, now(), until); e != nil {
			return nil, e
		}
		return M{"id": id, "url": origin + "/preview/" + token, "expiresAt": until}, nil
	case "DELETE":
		id := str(m, "id")
		if id == "" && m["all"] != true {
			return nil, errors.New("请选择预览链接")
		}
		if _, e := s.db.Exec("DELETE FROM bq_previews WHERE id=? OR ?", id, m["all"] == true); e != nil {
			return nil, e
		}
	default:
		return nil, errors.New("未知的预览操作")
	}
	links, e := rows(
		s.db,
		"SELECT id,run,sample,model<>'' chat,created,expires FROM bq_previews WHERE expires>? ORDER BY created DESC",
		now(),
	)
	return M{"enabled": enabled, "items": links, "origin": origin}, e
}

var publicRunPage = template.Must(template.New("publicRun").Parse(`<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>BQTrain · 训练预览</title>
<style>body{background:#f3f6f3;color:#1c322a;font:16px system-ui;max-width:46rem;margin:10vh auto;padding:1rem}main{background:white;padding:2rem;border-radius:18px}header{color:#116951;font-weight:bold}table{border-collapse:collapse;width:100%;font-variant-numeric:tabular-nums}td,th{padding:.6rem;text-align:right;border-bottom:1px solid #e0e5df}small{color:#50625d}</style>
<main><header>BQTrain · 训练预览</header><h1>{{.status}}</h1><p>步数 {{.steps}} / {{.total}}</p>
{{if .points}}<table><tr><th>步数</th><th>Loss</th><th>学习率</th><th>验证 Loss</th></tr>
{{range .points}}<tr><td>{{.step}}</td><td>{{.loss}}</td><td>{{.rate}}</td><td>{{.validation}}</td></tr>{{end}}</table>{{end}}
<p><small>只读 · 刷新以查看最新进度 · {{.until}} 失效</small></p></main></html>`))

func (s *Service) ServePreview(w http.ResponseWriter, r *http.Request, token string) {
	token, path, _ := strings.Cut(token, "/")
	if len(token) != 48 || strings.Contains(token, "/") || s.get("bq_preview_sharing", false) != true {
		http.NotFound(w, r)
		return
	}
	digest := sha256.Sum256([]byte(token))
	var id, file, model string
	var until int64
	if s.db.QueryRow("SELECT run,sample,model,expires FROM bq_previews WHERE digest=? AND expires>?", digest[:], now()).
		Scan(&id, &file, &model, &until) !=
		nil {
		http.NotFound(w, r)
		return
	}
	w.Header().
		Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; sandbox")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if model != "" {
		s.modelPreview(w, r, model, path)
		return
	}
	if path != "" || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	if file != "" {
		r.URL.RawQuery = url.Values{"path": {file}}.Encode()
		if _, err := s.trainingSample(w, r, id); err != sent {
			http.NotFound(w, r)
		}
		return
	}
	item, e := one(s.db, "SELECT record AS record_json FROM bq_train_runs WHERE id=?", id)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	data := obj(item["record"])
	rows, e := rows(s.db, "SELECT point AS point_json FROM bq_train_metrics WHERE id=? ORDER BY step DESC LIMIT 200", id)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	status := map[string]string{"running": "训练中", "completed": "已完成", "failed": "失败", "stopped": "已停止", "cancelled": "已取消"}[str(data, "status")]
	if status == "" {
		status = "训练记录"
	}
	number := func(v any) string {
		if x, ok := v.(float64); ok {
			return fmt.Sprintf("%.7g", x)
		}
		return "—"
	}
	points := []M{}
	steps := num(data, "final_step")
	for _, v := range rows {
		p := obj(v["point"])
		steps = max(steps, num(p, "step"))
		points = append(
			points,
			M{
				"step":       num(p, "step"),
				"loss":       number(p["loss"]),
				"rate":       number(p["learning_rate"]),
				"validation": number(p["eval_loss"]),
			},
		)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = publicRunPage.Execute(
		w,
		M{
			"status": status,
			"steps":  steps,
			"total":  num(data, "total_steps"),
			"points": points,
			"until":  time.UnixMilli(until).UTC().Format(time.RFC3339),
		},
	)
}

// Keep bookmarked endpoints separate from both provider secrets and sessions.
func (s *Service) workbenches(r *http.Request, m M) (any, error) {
	const kind = "workbench"
	switch r.Method {
	case "POST":
		u, e := url.Parse(strings.TrimSpace(str(m, "origin")))
		name := strings.TrimSpace(str(m, "name"))
		if e != nil || name == "" || len(name) > 320 || u.Hostname() == "" || u.User != nil ||
			u.Path != "" && u.Path != "/" ||
			u.Scheme != "https" && u.Scheme != "http" ||
			u.RawQuery != "" ||
			u.Fragment != "" {
			return nil, errors.New("请填写名称和工作台 HTTP(S) 地址，不能包含令牌或路径")
		}
		return M{"saved": true}, putItem(s.db, kind, randomID(), M{"name": name, "origin": u.Scheme + "://" + u.Host})
	case "GET":
		items, e := desktopItems(s.db, kind)
		return M{"items": items}, e
	case "DELETE":
		_, e := s.db.Exec("DELETE FROM bq_items WHERE kind=? AND id=?", kind, str(m, "id"))
		return M{"deleted": true}, e
	}
	return nil, pass
}
