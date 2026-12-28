package native

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func providerMetric(value any) (float64, bool) {
	var n float64
	switch x := value.(type) {
	case float64:
		n = x
	case int:
		n = float64(x)
	case string:
		val, e := strconv.ParseFloat(x, 64)
		if e != nil {
			return 0, false
		}
		n = val
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n <= 1e10
}

// A catalog is untrusted. Retain only bounded labels, dimensions and
// provider-declared capabilities. A missing price is different from zero.
func providerCard(kind string, row M) M {
	id := strings.TrimSpace(str(row, "id"))
	if id == "" || len(id) > 1024 || strings.ContainsAny(id, "\x00\r\n") {
		return nil
	}
	card := M{"id": id}
	for _, k := range []string{"display_name", "name"} {
		if name := str(row, k); name != "" && len(name) < 512 {
			card["name"] = name
			break
		}
	}
	caps := obj(row["capabilities"])
	model := obj(row["top_provider"])
	for key, values := range map[string][]any{
		"context": []any{row["context_length"], row["context_window"], row["max_context_length"], row["max_model_len"], row["inputTokenLimit"], model["context_length"], row["max_input_tokens"]},
		"output":  []any{row["max_output_tokens"], row["outputTokenLimit"], model["max_completion_tokens"]},
	} {
		for _, val := range values {
			if v, ok := providerMetric(val); ok && v > 0 {
				card[key] = int(v)
				break
			}
		}
	}
	for _, key := range []string{"tools", "vision", "reasoning", "embeddings"} {
		if v, ok := row[key].(bool); ok {
			card[key] = v
		} else if v, ok := caps[key].(bool); ok {
			card[key] = v
		}
	}
	if inputs := list(obj(row["architecture"])["input_modalities"]); inputs != nil {
		card["vision"] = slices.Contains(inputs, any("image"))
	}
	if params := list(row["supported_parameters"]); params != nil {
		card["tools"] = slices.Contains(params, any("tools"))
		card["reasoning"] = slices.Contains(params, any("reasoning")) || slices.Contains(params, any("reasoning_effort"))
	}
	if m, ok := providerMetric(row["multiplier"]); ok {
		card["multiplier"] = m
	}
	if kind == "openrouter" || kind == "vercel" {
		pricing := obj(row["pricing"])
		for dst, keys := range map[string][]string{"input_usd_million": {"prompt", "input"}, "output_usd_million": {"completion", "output"}, "cached_usd_million": {"input_cache_read", "input_cache_hit"}} {
			for _, key := range keys {
				if n, ok := providerMetric(pricing[key]); ok {
					card[dst] = n * 1e6
					break
				}
			}
		}
	}
	return card
}

func providerCards(kind string, items []any) ([]any, M) {
	ids := []any{}
	info := M{}
	size := 0
	for _, entry := range items {
		card := providerCard(kind, obj(entry))
		id := str(card, "id")
		if id == "" || info[id] != nil {
			continue
		}
		size += len(encode(card))
		if len(ids) >= 4096 || size > 2<<20 {
			break
		}
		info[id] = card
		ids = append(ids, id)
	}
	return ids, info
}
func (s *Service) syncCatalog(r *http.Request, p M) (M, error) {
	if p["is_enabled"] != true || !s.owner() {
		return nil, noAccess
	}
	id := str(p, "id")
	ctx, release := s.agentContext(r.Context(), "provider:"+id)
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	saved, e := providerByID(tx, id)
	if e != nil || saved["updated_at"] != p["updated_at"] || validateProvider(saved) != nil ||
		!nativeProvider(str(saved, "provider_type"), str(saved, "api_type")) {
		return nil, noAccess
	}
	key, e := s.secret(tx, providerKey, id, "")
	if e != nil {
		return nil, invalidCredential
	}
	tx.Rollback()
	c, e := s.providerConnection(ctx, saved, key)
	if e != nil {
		return nil, e
	}
	items, e := c.modelEntries(ctx)
	if e != nil {
		return nil, e
	}
	kind := str(saved, "provider_type")
	ids, info := providerCards(kind, items)
	if len(ids) == 0 {
		return nil, errors.New("此连接没有返回可用模型，请确认服务和账户权限")
	}
	selected := []any{}
	for _, v := range list(saved["models"]) {
		if slices.Contains(ids, v) || saved["local_account"] != true {
			selected = append(selected, v)
		}
	}
	if saved["local_account"] == true && len(selected) == 0 {
		selected = append(selected, ids...)
	}
	if !s.owner() {
		return nil, noAccess
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	result, e := s.db.ExecContext(
		ctx,
		"UPDATE llm_providers SET models_json=?,available_models_json=?,bq_model_card_json=?,updated_at=? WHERE id=? AND updated_at=?",
		encode(selected),
		encode(ids),
		encode(info),
		stamp,
		id,
		saved["updated_at"],
	)
	if e != nil {
		return nil, e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, errors.New("连接已更改，请重新同步")
	}
	s.revoke("provider:" + id)
	return M{"count": len(ids), "models": ids, "model_info": info}, nil
}
func (s *Service) providerPrices() (M, error) {
	entries, e := providerRows(s.db, " WHERE is_enabled=1")
	if e != nil {
		return nil, e
	}
	result := M{}
	for _, p := range entries {
		prices := M{}
		for key, entry := range obj(p["model_info"]) {
			card := obj(entry)
			if card["input_usd_million"] != nil || card["output_usd_million"] != nil || card["multiplier"] != nil {
				prices[key] = card
			}
		}
		if len(prices) > 0 {
			result[str(p, "id")] = prices
		}
	}
	return M{"providers": result, "unit": "USD / 1M tokens"}, nil
}
