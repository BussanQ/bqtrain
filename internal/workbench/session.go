package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/native"
)

const sessionLifetime = 12 * time.Hour

type session struct {
	id, alias, client, listener string
	version                     int64
	created, expires            time.Time
	ctx                         context.Context
	cancel                      context.CancelFunc
}
type attempt struct {
	start time.Time
	count int
}
type sessions struct {
	sync.Mutex
	current   map[[32]byte]session
	attempts  map[string]attempt
	expensive chan struct{}
	ctx       context.Context
}

func (s *sessions) init(ctx context.Context) {
	s.ctx = ctx
	s.current = map[[32]byte]session{}
	s.attempts = map[string]attempt{}
	s.expensive = make(chan struct{}, 2)
}

func secret() string {
	var buf [32]byte
	rand.Read(buf[:])
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func (s *sessions) issue(w http.ResponseWriter, r *http.Request, name string, a native.Identity) {
	token := secret()
	start := time.Now()
	expires := start.Add(sessionLifetime)
	ctx, cancel := context.WithDeadline(s.ctx, expires)
	s.Lock()
	for k, value := range s.current {
		if value.ctx.Err() != nil {
			value.cancel()
			delete(s.current, k)
		}
	}
	s.current[sha256.Sum256([]byte(token))] = session{
		listener: name,
		id:       a.ID,
		alias:    a.Alias,
		client:   r.UserAgent(),
		version:  a.Version,
		created:  start,
		expires:  expires,
		ctx:      ctx,
		cancel:   cancel,
	}
	s.Unlock()
	http.SetCookie(
		w,
		&http.Cookie{
			Name:     name,
			Value:    token,
			Secure:   access(r).secure,
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Path:     "/",
			MaxAge:   int(sessionLifetime.Seconds()),
		},
	)
}

func (s *sessions) find(r *http.Request, name string) (session, bool) {
	c, e := r.Cookie(name)
	if e != nil {
		return session{}, false
	}
	digest := sha256.Sum256([]byte(c.Value))
	s.Lock()
	defer s.Unlock()
	v, ok := s.current[digest]
	if !ok || v.ctx.Err() != nil {
		delete(s.current, digest)
		return session{}, false
	}
	return v, v.listener == name
}

func (s *sessions) revokeListener(name string) {
	s.Lock()
	defer s.Unlock()
	for k, v := range s.current {
		if v.listener == name {
			v.cancel()
			delete(s.current, k)
		}
	}
}
func (s *sessions) revokeID(id string) {
	s.Lock()
	defer s.Unlock()
	for k, v := range s.current {
		if id == "" || v.id == id {
			v.cancel()
			delete(s.current, k)
		}
	}
}
func (s *sessions) list() []M {
	s.Lock()
	defer s.Unlock()
	result := []M{}
	for k, v := range s.current {
		if v.ctx.Err() == nil {
			result = append(
				result,
				M{
					"session":   fmt.Sprintf("%x", k[:12]),
					"id":        v.id,
					"alias":     v.alias,
					"agent":     v.client,
					"createdAt": v.created.UnixMilli(),
					"expiresAt": v.expires.UnixMilli(),
				},
			)
		}
	}
	return result
}
func (s *sessions) revoke(key string) {
	s.Lock()
	defer s.Unlock()
	for k, v := range s.current {
		if fmt.Sprintf("%x", k[:12]) == key {
			v.cancel()
			delete(s.current, k)
		}
	}
}

func (s *sessions) logout(w http.ResponseWriter, r *http.Request, name string) {
	if c, err := r.Cookie(name); err == nil {
		digest := sha256.Sum256([]byte(c.Value))
		s.Lock()
		if v, ok := s.current[digest]; ok && v.listener == name {
			v.cancel()
			delete(s.current, digest)
		}
		s.Unlock()
	}
	http.SetCookie(
		w,
		&http.Cookie{
			Name:     name,
			Secure:   access(r).secure,
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Path:     "/",
			MaxAge:   -1,
		},
	)
}

func (s *sessions) limit(address string) bool {
	s.Lock()
	defer s.Unlock()
	start := time.Now()
	for ip, a := range s.attempts {
		if start.Sub(a.start) >= time.Minute {
			delete(s.attempts, ip)
		}
	}
	host, _, _ := net.SplitHostPort(address)
	value, ok := s.attempts[host]
	if !ok {
		if len(s.attempts) >= 4096 {
			return false
		}
		value.start = start
	}
	if value.count >= 10 {
		return false
	}
	value.count++
	s.attempts[host] = value
	return true
}

func (b *Workbench) auth(w http.ResponseWriter, r *http.Request, cookie string) {
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/session/logout":
		b.sessions.logout(w, r, cookie)
		reply(w, 200, M{"signedOut": true})
		return
	case "/api/session/login", "/api/session/setup", "/api/session/password":
	default:
		http.NotFound(w, r)
		return
	}
	data, err := read(r, 8192)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if !b.sessions.limit(r.RemoteAddr) {
		fail(w, 429, errors.New("尝试次数过多，请稍后再试"))
		return
	}
	select {
	case b.sessions.expensive <- struct{}{}:
		defer func() { <-b.sessions.expensive }()
	default:
		fail(w, 429, errors.New("登录繁忙，请稍后再试"))
		return
	}
	var a native.Identity
	switch r.URL.Path {
	case "/api/session/password":
		value, ok := b.sessions.find(r, cookie)
		if !ok {
			fail(w, 401, errAuth)
			return
		}
		a, err = b.Owner.ResolveLogin(value.id, value.version)
		if err == nil {
			a, err = b.Owner.ChangeLogin(a, field(data, "current"), field(data, "password"), field(data, "alias"))
			if err == nil {
				b.sessions.revokeID(a.ID)
			}
		}
	default:
		code := ""
		if r.URL.Path == "/api/session/setup" {
			code = field(data, "code")
			if code == "" {
				fail(w, 400, errors.New("请填写一次性设置码"))
				return
			}
		}
		a, err = b.Owner.SignIn(field(data, "alias"), field(data, "password"), code)
	}
	if err != nil {
		fail(w, 401, err)
		return
	}
	b.sessions.logout(w, r, cookie)
	w.Header().Del("Set-Cookie")
	b.sessions.issue(w, r, cookie, a)
	reply(w, 200, a)
}

func read(r *http.Request, limit int64) (M, error) {
	var data M
	if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" || r.Body == nil {
		return nil, errors.New("需要 JSON 请求体")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(body)) > limit || json.Unmarshal(body, &data) != nil || data == nil {
		return nil, errors.New("请求格式无效或内容过大")
	}
	return data, nil
}
func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, err error) { reply(w, status, M{"detail": err.Error()}) }
func field(m M, key string) string                      { v, _ := m[key].(string); return v }

var errAuth = errors.New("登录已失效，请重新登录")
