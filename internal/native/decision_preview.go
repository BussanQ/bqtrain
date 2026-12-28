package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Resolve a default only among explicitly published local models. An API
// client's original grant still has to allow that exact ID in systemOne.
func (s *Service) defaultDecision() string {
	for _, item := range s.decisionModels(true) {
		if item["default"] == true {
			return str(item, "id")
		}
	}
	return ""
}

func (s *Service) editDecision(ctx context.Context, method string, m M) (M, error) {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	id := str(m, "id")
	item, e := desktopItem(tx, decisionItems, id)
	if e != nil {
		return nil, e
	}
	if method == "DELETE" {
		if _, e = tx.Exec("DELETE FROM bq_items WHERE kind=? AND id=?", decisionItems, id); e != nil {
			return nil, e
		}
		return M{"removed": true}, tx.Commit()
	}
	if str(item, "provider") != "" {
		return nil, noAccess
	}
	publish, change := m["publish"].(bool)
	asDefault, choose := m["default"].(bool)
	if !change && !choose || m["publish"] != nil && !change || m["default"] != nil && !choose {
		return nil, noAccess
	}
	if change {
		if publish && !decisionAvailable(item) {
			return nil, errors.New("决策模型已移动或变更")
		}
		item["publish"] = publish
		if !publish {
			item["default"] = false
		}
	}
	if choose {
		if asDefault {
			if item["publish"] != true || !decisionAvailable(item) {
				return nil, errors.New("请先为有效的本机决策模型开放 API")
			}
			if _, e = tx.Exec(`UPDATE bq_items SET item=json_set(item,'$.default',json('false')) WHERE kind=? AND json_extract(item,'$.default')=1`, decisionItems); e != nil {
				return nil, e
			}
		}
		item["default"] = asDefault
	}
	if e := putItem(tx, decisionItems, id, item); e != nil {
		return nil, e
	}
	return item, tx.Commit()
}

func decisionAvailable(item M) bool {
	path := str(item, "model")
	layout := decisionLayout(path)
	return layout != "" && layout == item["layout"] && trainedWeights(path)
}

// The example carries only the validated public request, never connection
// credentials or local paths. One line of JSON cannot end the quoted here-doc.
func decisionCurl(payload M) string {
	return `curl --fail-with-body --silent --show-error --request POST "$BQTRAIN_API_BASE/systemone" \
  --header "Authorization: Bearer $BQTRAIN_API_KEY" \
  --header "Content-Type: application/json" \
  --data-binary @- <<'BQTRAIN_JSON'
` + encode(payload) + "\nBQTRAIN_JSON\n"
}

func (s *Service) previewDecision(r *http.Request, m M) (M, error) {
	if !s.owner() || s.member != nil || r.Method != "POST" || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	payload, e := decisionPayload(m)
	if e != nil {
		return nil, e
	}
	id, job := str(m, "model"), str(m, "job_id")
	if id != "" && job != "" || id == "" && job == "" {
		return nil, errors.New("请选择一个决策模型或训练记录")
	}
	published := false
	if id != "" {
		item, e := desktopItem(s.db, decisionItems, id)
		if e != nil {
			return nil, noAccess
		}
		if str(item, "provider") == "" {
			if !decisionAvailable(item) {
				return nil, errors.New("决策模型已移动或变更")
			}
			published = item["publish"] == true
			payload["model"] = id
		} else {
			// Previewing does not call the provider or grant permission to do so.
			p, e := providerByID(s.db, str(item, "provider"))
			if e != nil || p["is_enabled"] != true || p["base_url"] != item["endpoint"] || p["api_type"] != "systemone" {
				return nil, noAccess
			}
			payload["model"] = item["model"]
		}
		if item["layout"] == "laya" && (len(list(payload["images"])) > 0 || len(list(payload["audio"])) > 0) {
			return nil, errors.New("Laya 仅支持文本状态")
		}
	} else {
		if !jobKey.MatchString(job) {
			return nil, noAccess
		}
		row, e := one(s.db, "SELECT config AS config_json FROM bq_train_runs WHERE id=? AND media=0", job)
		if e != nil || obj(row["config"])["is_decision"] != true {
			return nil, noAccess
		}
		payload["job_id"] = job
	}
	out := M{"payload": payload, "published": published}
	if published {
		out["curl"] = decisionCurl(payload)
	}
	return out, nil
}

func checkDecisionAnswers(questions, answers M) error {
	if len(answers) != len(questions) {
		return errors.New("决策引擎返回的问题数量不符")
	}
	for name, q := range questions {
		if obj(answers[name])["type"] != obj(q)["type"] {
			return fmt.Errorf("问题 %s 没有对应答案", name)
		}
	}
	return nil
}

func decisionUsage(result M) M {
	usage := obj(result["usage"])
	input, _ := usage["input_tokens"].(float64)
	if input <= 0 || input > 1<<30 || float64(int(input)) != input {
		return nil
	}
	return M{"input_tokens": int(input), "output_tokens": 0}
}
