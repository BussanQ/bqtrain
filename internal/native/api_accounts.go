package native

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

func grantModels(m M) ([]string, error) {
	allowed := []string{}
	if value, set := m["models"]; set {
		modelList, ok := value.([]any)
		if !ok || len(modelList) > 256 {
			return nil, errors.New("模型授权无效")
		}
		for _, v := range modelList {
			model, ok := v.(string)
			if !ok || model == "" || len(model) > 1024 || strings.ContainsAny(model, "/\\\x00\r\n") {
				return nil, errors.New("请使用 API 返回的模型 ID")
			}
			if !slices.Contains(allowed, model) {
				allowed = append(allowed, model)
			}
		}
	}

	return allowed, nil
}

func (s *Service) apiKeys(r *http.Request, p string, m M) (any, error) {
	id := strings.TrimPrefix(strings.TrimPrefix(p, "auth/api-keys"), "/")
	switch r.Method {
	case "GET":
		if id != "" && p != "settings/connection-models" {
			return nil, pass
		}
		items, e := rows(
			s.db,
			`SELECT k.id,k.prefix key_prefix,k.name,k.created created_at,k.expires expires_at,k.last_used last_used_at,
        COALESCE(g.models,'[]') models_json,m.id member_id,m.name member_name,COALESCE(m.active,1) member_active
        FROM bq_api_keys k LEFT JOIN bq_api_grants g ON k.id=g.key_id
        LEFT JOIN bq_member_keys a ON k.id=a.key_id LEFT JOIN bq_api_members m ON m.id=a.member_id ORDER BY k.id DESC`,
		)
		if e != nil {
			return nil, e
		}
		for _, v := range items {
			v["access"] = "inference"
			v["is_active"] = num(v, "member_active") == 1 &&
				(v["expires_at"] == nil || str(v, "expires_at") > time.Now().UTC().Format(time.RFC3339))
		}
		members, e := membersForAPI(s.db)
		if e != nil {
			return nil, e
		}
		addr := ""
		models := []string{}
		if id := s.encoderID(); id != "" {
			models = append(models, id)
		}
		s.mu.Lock()
		if s.public != nil {
			addr = "http://" + s.public.Addr + "/v1"
		}
		for _, server := range s.models {
			if !server.stopping {
				models = append(models, server.publicID())
			}
		}
		s.mu.Unlock()
		return M{"api_keys": items, "endpoint": addr, "models": models, "accounts": members}, nil
	case "DELETE":
		if id == "" {
			return nil, pass
		}
		result, e := s.db.Exec("DELETE FROM bq_api_keys WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil, errors.New("密钥已不存在")
		}
		return M{"revoked": true}, nil
	case "POST", "PATCH":
		if (r.Method == "PATCH") != (id != "") || p == "settings/connection-models" {
			return nil, pass
		}
	default:
		return nil, pass
	}
	name := strings.TrimSpace(str(m, "name"))
	if name == "" || len([]rune(name)) > 128 || m["access"] != "inference" {
		return nil, errors.New("请填写名称，仅支持本机推理权限")
	}
	allowed, e := grantModels(m)
	if e != nil {
		return nil, e
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var keyID int64
	response := M{"name": name}
	if r.Method == "PATCH" {
		if e = tx.QueryRow("UPDATE bq_api_keys SET name=? WHERE id=? RETURNING id", name, id).Scan(&keyID); e != nil {
			return nil, errors.New("密钥已不存在")
		}
	} else {
		var expiry any
		if m["expires_in_days"] != nil {
			days := num(m, "expires_in_days")
			if days < 1 || days > 3650 || float64(days) != m["expires_in_days"] {
				return nil, errors.New("有效期需为 1 至 3650 天的整数")
			}
			expiry = time.Now().UTC().AddDate(0, 0, days).Format(time.RFC3339)
		}
		key := "bqk-" + randomID()
		digest := sha256.Sum256([]byte("Bearer " + key))
		e = tx.QueryRow("INSERT INTO bq_api_keys(digest,prefix,name,created,expires) VALUES(?,?,?,?,?) RETURNING id", digest[:], key[:12], name, time.Now().UTC().Format(time.RFC3339), expiry).Scan(&keyID)
		if e != nil {
			return nil, e
		}
		if member, ok := m["member_id"]; ok && member != "" {
			id, ok := member.(string)
			if !ok || id == "" {
				return nil, errors.New("无效的成员")
			}
			res, err := tx.Exec("INSERT INTO bq_member_keys(key_id,member_id) SELECT ?,id FROM bq_api_members WHERE id=? AND active=1", keyID, id)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return nil, errors.New("指定的成员不存在或已停用")
			}
		}
		response["key"] = key
	}
	if _, set := m["models"]; set {
		if _, e = tx.Exec("INSERT OR REPLACE INTO bq_api_grants(key_id,models) VALUES(?,?)", keyID, encode(allowed)); e != nil {
			return nil, e
		}
	}
	response["id"] = keyID
	return response, tx.Commit()
}

// Member and key policies are intersected on every request. An empty list at
// one level leaves the other level intact, including when lists are disjoint.
type apiGrant struct{ member, key []string }

func (g apiGrant) allows(id string) bool {
	return (len(g.member) == 0 || slices.Contains(g.member, id)) && (len(g.key) == 0 || slices.Contains(g.key, id))
}

func (s *Service) authorizedAPIKey(digest []byte) (apiGrant, bool) {
	now := time.Now().UTC().Format(time.RFC3339)
	var key, member string
	e := s.db.QueryRow(`UPDATE bq_api_keys SET last_used=? WHERE digest=? AND (expires IS NULL OR expires>?)
    AND NOT EXISTS (SELECT 1 FROM bq_member_keys k LEFT JOIN bq_api_members m ON k.member_id=m.id WHERE k.key_id=bq_api_keys.id AND COALESCE(m.active,0)<>1)
    RETURNING COALESCE((SELECT models FROM bq_api_grants WHERE key_id=bq_api_keys.id),'[]'),
    COALESCE((SELECT m.models FROM bq_api_members m JOIN bq_member_keys k ON k.member_id=m.id WHERE k.key_id=bq_api_keys.id),'[]')`, now, digest, now).Scan(&key, &member)
	var g apiGrant
	if e != nil || json.Unmarshal([]byte(key), &g.key) != nil || g.key == nil || json.Unmarshal([]byte(member), &g.member) != nil ||
		g.member == nil {
		return apiGrant{}, false
	}
	return g, true
}

func membersForAPI(db reader) ([]M, error) {
	members, e := rows(db, `SELECT m.id,m.name,m.active,m.created, m.models models_json,COUNT(k.key_id) key_count
      FROM bq_api_members m LEFT JOIN bq_member_keys k ON k.member_id=m.id GROUP BY m.id ORDER BY m.created,m.name`)
	for _, member := range members {
		member["active"] = num(member, "active") == 1
	}
	return members, e
}

func (s *Service) accounts(r *http.Request, p string, m M) (any, error) {
	id := strings.TrimPrefix(strings.TrimPrefix(p, "auth/accounts"), "/")
	if r.Method == "GET" && id == "" {
		accounts, e := membersForAPI(s.db)
		if e != nil {
			return nil, e
		}
		models := []string{}
		if id := s.encoderID(); id != "" {
			models = append(models, id)
		}
		s.mu.Lock()
		for _, srv := range s.models {
			if !srv.stopping {
				models = append(models, srv.publicID())
			}
		}
		s.mu.Unlock()
		return M{"accounts": accounts, "models": models}, nil
	}
	if id != "" && !jobKey.MatchString(id) {
		return nil, pass
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if id != "" {
		v, e := one(tx, "SELECT id,name,active,models models_json FROM bq_api_members WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		switch r.Method {
		case "DELETE":
			if _, e = tx.Exec("DELETE FROM bq_api_keys WHERE id IN (SELECT key_id FROM bq_member_keys WHERE member_id=?)", id); e != nil {
				return nil, e
			}
			if _, e = tx.Exec("DELETE FROM bq_api_members WHERE id=?", id); e != nil {
				return nil, e
			}
			return M{"deleted": true}, tx.Commit()
		case "PATCH":
			if _, ok := m["name"]; !ok {
				m["name"] = v["name"]
			}
			if _, ok := m["models"]; !ok {
				m["models"] = v["models"]
			}
			if _, ok := m["active"]; !ok {
				m["active"] = num(v, "active") == 1
			}
		default:
			return nil, pass
		}
	} else if r.Method == "POST" {
		id = randomID()
		m["active"] = true
	} else {
		return nil, pass
	}
	name := strings.TrimSpace(str(m, "name"))
	active, ok := m["active"].(bool)
	if !ok || name == "" || len([]rune(name)) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, errors.New("请填写 1 至 80 个字符的成员名称并检查启用状态")
	}
	allowed, e := grantModels(m)
	if e != nil {
		return nil, e
	}
	var count int
	if e = tx.QueryRow("SELECT COUNT(*) FROM bq_api_members WHERE name=? AND id<>?", name, id).Scan(&count); e != nil {
		return nil, e
	}
	if count != 0 {
		return nil, errors.New("成员名称已使用")
	}
	_, e = tx.Exec(`INSERT INTO bq_api_members(id,name,active,models,created) VALUES(?,?,?,?,?)
    ON CONFLICT(id) DO UPDATE SET name=excluded.name,active=excluded.active,models=excluded.models`, id, name, active, encode(allowed), now())
	if e != nil {
		return nil, e
	}
	return M{"id": id, "name": name, "active": active, "models": allowed}, tx.Commit()
}
