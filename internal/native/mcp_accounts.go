package native

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Google connectors may explicitly reuse a desktop client's configuration.
// Never copy a user's grant or share an OAuth session across services.
func (s *Service) copyGoogleClient(tx *sql.Tx, app string, m M) error {
	src := obj(m["google_client_source"])
	if len(src) == 0 {
		return nil
	}
	if knownConnector(app).category != "Google" || str(m, "oauth_client_secret") != "" {
		return noAccess
	}
	id := str(src, "id")
	cfg, e := connector(tx, id)
	if e != nil || cfg["updated_at"] != str(src, "if_updated_at") ||
		knownConnector(str(cfg, "connector_id")).category != "Google" ||
		str(cfg, "oauth_client_id") == "" {
		return errors.New("Google 客户端配置已改变，请刷新")
	}
	secret, e := s.secret(tx, oauthClientSecret, id, "")
	if e != nil {
		return e
	}
	m["oauth_client_id"], m["oauth_client_secret"], m["clear_oauth_secret"] = cfg["oauth_client_id"], secret, true
	return nil
}

func (s *Service) replaceGoogleClient(r *http.Request, m M) (M, error) {
	if r.Method != "PUT" || !s.owner() || !s.cfg.Tools || s.member != nil || location(r.Context()).Remote ||
		m["confirmed"] != true {
		return nil, noAccess
	}
	targets := list(m["targets"])
	previous := str(m, "previous_client_id")
	next := strings.TrimSpace(str(m, "client_id"))
	secret := str(m, "client_secret")
	if previous == "" || next == "" || len(targets) == 0 || len(targets) > 128 {
		return nil, errors.New("请选择要更换的客户端和连接")
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	ids := []string{}
	for _, entry := range targets {
		target := obj(entry)
		id := str(target, "id")
		cfg, e := connector(tx, id)
		if e != nil || cfg["updated_at"] != str(target, "if_updated_at") ||
			knownConnector(str(cfg, "connector_id")).category != "Google" ||
			cfg["oauth_client_id"] != previous {
			return nil, errors.New("选择的连接或客户端已改变，请重新检查")
		}
		if e = s.applyConnectorAuth(tx, cfg, id, M{"oauth_client_id": next, "oauth_client_secret": secret, "clear_oauth_secret": true}); e != nil {
			return nil, e
		}
		cfg["updated_at"] = randomID()
		if _, e = tx.Exec("UPDATE bq_connectors SET config=? WHERE id=?", encode(cfg), id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	for _, id := range ids {
		s.revoke(id)
	}
	return M{"updated": len(ids)}, nil
}

func (s *Service) connectorAccount(r *http.Request, id string, m M) (M, error) {
	if r.Method != "POST" || !s.owner() || !s.cfg.Tools || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	ctx, release := s.agentContext(r.Context(), id)
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cfg, e := connector(s.db, id)
	if e != nil || cfg["updated_at"] != str(m, "if_updated_at") {
		return nil, noAccess
	}
	info := knownConnector(str(cfg, "connector_id"))
	if !info.native() {
		return nil, noAccess
	}
	h, e := s.headers(s.db, id)
	if e != nil {
		return nil, e
	}
	h, e = s.authorizeConnector(ctx, cfg, h)
	if e != nil {
		return nil, e
	}
	c, e := s.directClient(ctx, info, str(cfg, "url"), h)
	if e != nil {
		return nil, e
	}
	var result any
	var field string
	switch info.id {
	case "gmail":
		result, e = c.request("GET", "/profile", nil, nil, false)
		field = "emailAddress"
	case "google-drive":
		result, e = c.request("GET", "/about", url.Values{"fields": {"user(emailAddress)"}}, nil, false)
		result = obj(result)["user"]
		field = "emailAddress"
	case "google-calendar":
		result, e = c.request("GET", "/calendars/primary", url.Values{"fields": {"id"}}, nil, false)
		field = "id"
	case "discord":
		result, e = c.request("GET", "/users/@me", nil, nil, false)
		field = "username"
	case "telegram":
		result, e = c.request("POST", "/getMe", nil, M{}, false)
		field = "username"
	case "dropbox":
		result, e = c.request("POST", "/users/get_current_account", nil, json.RawMessage("null"), false)
		field = "email"
	default:
		return nil, errors.New("当前授权范围不提供账户信息")
	}
	if e != nil {
		return nil, e
	}
	value := strings.TrimSpace(str(obj(result), field))
	if value == "" && obj(result)["id"] != nil {
		value = fmt.Sprint(obj(result)["id"])
	}
	if value == "" || len(value) > 512 || ctx.Err() != nil || !s.owner() {
		return nil, errors.New("没有可显示的账户信息")
	}
	return M{"account": value}, nil
}
