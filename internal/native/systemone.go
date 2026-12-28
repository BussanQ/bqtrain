package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const decisionItems = "systemone"

func (s *Service) decisionModels(public bool) []M {
	entries, e := desktopItems(s.db, decisionItems)
	if e != nil {
		return nil
	}
	return slices.DeleteFunc(
		entries,
		func(item M) bool { return public && (item["publish"] != true || item["provider"] != "") },
	)
}
func (s *Service) publicDecisions() []string {
	ids := []string{}
	for _, item := range s.decisionModels(true) {
		ids = append(ids, str(item, "id"))
	}
	return ids
}

func (s *Service) systemOneSettings(r *http.Request, m M) (any, error) {
	switch r.Method {
	case "POST":
		name := strings.TrimSpace(str(m, "name"))
		if name == "" || len(name) > 240 {
			return nil, errors.New("请填写决策模型名称")
		}
		provider, model := str(m, "provider"), str(m, "model")
		item := M{"name": name, "provider": provider, "model": model, "publish": false}
		if provider == "" {
			if !filepath.IsAbs(model) || decisionLayout(model) == "" || !trainedWeights(model) {
				return nil, errors.New("需要本机完整的 Laya、Clef 或 d1 检查点")
			}
			item["layout"] = decisionLayout(model)
		} else {
			p, e := providerByID(s.db, provider)
			if e != nil || p["is_enabled"] != true || p["api_type"] != "systemone" || strings.TrimSpace(model) == "" {
				return nil, errors.New("请选择有效的 SystemOne 连接和远程模型")
			}
			item["layout"] = "SystemOne"
			item["endpoint"] = p["base_url"]
		}
		return item, putItem(s.db, decisionItems, "bqd-"+randomID()[:20], item)
	case "PATCH", "DELETE":
		return s.editDecision(r.Context(), r.Method, m)
	case "GET":
		configs := s.decisionModels(false)
		for _, entry := range configs {
			if str(entry, "provider") == "" {
				entry["available"] = decisionAvailable(entry)
			} else {
				p, e := providerByID(s.db, str(entry, "provider"))
				entry["available"] = e == nil && p["is_enabled"] == true && p["base_url"] == entry["endpoint"] && p["api_type"] == "systemone"
			}
		}
		connections, e := rows(
			s.db,
			"SELECT id,display_name name,models_json FROM llm_providers WHERE api_type='systemone' AND is_enabled=1",
		)
		addr := ""
		s.mu.Lock()
		if s.public != nil && !location(r.Context()).Remote {
			addr = "http://" + s.public.Addr + "/v1"
		}
		s.mu.Unlock()
		return M{"items": configs, "providers": connections, "endpoint": addr}, e
	}
	return nil, pass
}

func (s *Service) systemOne(ctx context.Context, m M, grant *apiGrant) (M, error) {
	id := str(m, "model")
	item, e := desktopItem(s.db, decisionItems, id)
	if e != nil || id == "" ||
		grant != nil && (!grant.allows(id) || item["publish"] != true || str(item, "provider") != "") {
		return nil, noAccess
	}
	model, provider := str(item, "model"), str(item, "provider")
	if provider == "" {
		if !decisionAvailable(item) {
			return nil, errors.New("决策模型已移动或变更")
		}
		return s.decide(ctx, m, model, 4096)
	}
	if m["allow_external"] != true {
		return nil, errors.New("请先确认向外部服务发送状态和问题")
	}
	payload, e := decisionPayload(m)
	if e != nil {
		return nil, e
	}
	srv, e := s.externalServer(provider, model)
	if e != nil {
		return nil, e
	}
	c := srv.external
	if c.config["api_type"] != "systemone" || c.config["base_url"] != item["endpoint"] {
		return nil, errors.New("外部决策地址已改变，请重新添加连接")
	}
	payload["model"] = model
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, e := c.request(ctx, "/systemone", payload)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	out, e := c.json(res.Body)
	if e != nil || len(obj(out["answers"])) == 0 {
		return nil, badReply
	}
	return out, nil
}

func (s *Service) decisionAPI(w http.ResponseWriter, r *http.Request, grant apiGrant) {
	var payload M
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if r.Method != "POST" || e != nil || json.Unmarshal(raw, &payload) != nil || payload["questions"] == nil {
		apiError(w, 400, "invalid_request", "Expected model, state and questions")
		return
	}
	if payload["model"] == nil || payload["model"] == "" || payload["model"] == "default" {
		payload["model"] = s.defaultDecision()
	}
	finish := s.trackAPI(grant, randomID(), r.URL.Path, str(payload, "model"))
	out, e := s.systemOne(r.Context(), payload, &grant)
	if e != nil {
		finish("failed", nil)
		apiError(w, 400, "invalid_request", "Check model, access and questions")
		return
	}
	finish("completed", obj(out["usage"]))
	respond(w, 200, out)
}
