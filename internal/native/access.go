package native

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const OwnerID = "owner"

type Identity struct {
	ID      string   `json:"id"`
	Alias   string   `json:"alias"`
	Name    string   `json:"name"`
	Owner   bool     `json:"owner"`
	Models  []string `json:"models"`
	Version int64    `json:"-"`
}

const signInSchema = `
CREATE TABLE IF NOT EXISTS bq_logins(
 id TEXT PRIMARY KEY,
 member TEXT UNIQUE REFERENCES bq_api_members(id) ON DELETE CASCADE,
 alias TEXT NOT NULL UNIQUE,
 salt BLOB, verifier BLOB,
 setup BLOB UNIQUE, deadline INTEGER,
 version INTEGER NOT NULL DEFAULT 1,
 CHECK ((member IS NULL AND id='owner') OR (member IS NOT NULL AND member=id AND id<>'owner'))
);
CREATE TRIGGER IF NOT EXISTS bq_disable_member AFTER UPDATE OF active ON bq_api_members
 WHEN NEW.active=0 BEGIN
 UPDATE bq_logins SET version=version+1,setup=NULL,deadline=NULL WHERE member=NEW.id;
END;
`

var errSignIn = errors.New("登录名、密码或设置码无效，请重新输入")
var errAlias = errors.New("登录名已占用或无效，请使用 1 至 64 个字母、数字、点、下划线或短横线")

func loginAlias(value string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(value))
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return "", errAlias
	}
	for _, r := range name {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-", r)) {
			return "", errAlias
		}
	}
	return name, nil
}

func hashPassword(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(strings.TrimSpace(password)) < 10 || len(password) > 512 ||
		strings.ContainsAny(password, "\x00\r\n") {
		return errors.New("密码需至少 10 个字符，最多 512 字节，不能包含换行符")
	}
	return nil
}

// Only an existing owner session or the local console can issue setup codes.
// Never return a previously issued code. A reset invalidates all old sessions.
func (s *Service) IssueSetup(id, alias string) (M, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var member any
	if id != OwnerID {
		var enabled bool
		if tx.QueryRow("SELECT active FROM bq_api_members WHERE id=?", id).Scan(&enabled) != nil || !enabled {
			return nil, errors.New("请先启用成员")
		}
		member = id
	}
	if alias == "" {
		if e = tx.QueryRow("SELECT alias FROM bq_logins WHERE id=?", id).Scan(&alias); e != nil &&
			!errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if alias == "" && id == OwnerID {
			alias = OwnerID
		}
	}
	alias, e = loginAlias(alias)
	if e != nil || id != OwnerID && alias == OwnerID {
		return nil, errAlias
	}
	var key [20]byte
	rand.Read(key[:])
	code := base64.RawURLEncoding.EncodeToString(key[:])
	digest := sha256.Sum256([]byte(code))
	until := time.Now().Add(20 * time.Minute).UnixMilli()
	_, e = tx.Exec(`INSERT INTO bq_logins(id,member,alias,setup,deadline) VALUES(?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET alias=excluded.alias,salt=NULL,verifier=NULL,setup=excluded.setup,deadline=excluded.deadline,version=version+1`, id, member, alias, digest[:], until)
	if e != nil {
		return nil, errAlias
	}
	return M{"id": id, "alias": alias, "code": code, "expiresAt": until}, tx.Commit()
}

func (s *Service) Logins() ([]M, error) {
	return rows(
		s.db,
		`SELECT id,alias,verifier IS NOT NULL configured,deadline expiresAt FROM bq_logins ORDER BY member IS NOT NULL,alias`,
	)
}

func (s *Service) LoginEnabled(id string) (bool, error) {
	var ok bool
	e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM bq_logins WHERE id=? AND verifier IS NOT NULL)", id).Scan(&ok)
	return ok, e
}

func (s *Service) DisableLogin(id string) error {
	if id == OwnerID {
		return errors.New("请在本机重置属主登录")
	}
	_, e := s.db.Exec(
		"UPDATE bq_logins SET salt=NULL,verifier=NULL,setup=NULL,deadline=NULL,version=version+1 WHERE id=?",
		id,
	)
	return e
}

func (s *Service) ResolveLogin(id string, version int64) (Identity, error) {
	var a Identity
	var models string
	e := s.db.QueryRow(`SELECT l.id,l.alias,COALESCE(m.name,l.alias),l.version,COALESCE(m.models,'[]')
 FROM bq_logins l LEFT JOIN bq_api_members m ON m.id=l.member WHERE l.id=? AND l.version=? AND l.verifier IS NOT NULL AND (l.member IS NULL OR m.active=1)`, id, version).Scan(&a.ID, &a.Alias, &a.Name, &a.Version, &models)
	if e != nil || json.Unmarshal([]byte(models), &a.Models) != nil || a.Models == nil {
		return Identity{}, errSignIn
	}
	a.Owner = a.ID == OwnerID
	return a, nil
}

func (s *Service) SignIn(alias, password, setup string) (Identity, error) {
	alias, e := loginAlias(alias)
	if e != nil || len(password) > 512 || len(setup) > 100 {
		return Identity{}, errSignIn
	}
	var id string
	var salt, verifier []byte
	var version int64
	if setup != "" {
		if e = validatePassword(password); e != nil {
			return Identity{}, e
		}
		digest := sha256.Sum256([]byte(strings.TrimSpace(setup)))
		salt = make([]byte, 16)
		rand.Read(salt)
		verifier = hashPassword(password, salt)
		e = s.db.QueryRow(`UPDATE bq_logins SET salt=?,verifier=?,setup=NULL,deadline=NULL,version=version+1 WHERE alias=? AND setup=? AND deadline>?
  AND (member IS NULL OR EXISTS(SELECT 1 FROM bq_api_members WHERE id=member AND active=1)) RETURNING id,version`,
			salt, verifier, alias, digest[:], now()).
			Scan(&id, &version)
		if e != nil {
			return Identity{}, errSignIn
		}
	} else {
		e = s.db.QueryRow("SELECT id,salt,verifier,version FROM bq_logins WHERE alias=? AND verifier IS NOT NULL", alias).Scan(&id, &salt, &verifier, &version)
		if e != nil || len(salt) != 16 {
			salt = make([]byte, 16)
		}
		check := hashPassword(password, salt)
		if e != nil || subtle.ConstantTimeCompare(check, verifier) != 1 {
			return Identity{}, errSignIn
		}
	}
	return s.ResolveLogin(id, version)
}

func (s *Service) ChangeLogin(a Identity, current, newPassword, alias string) (Identity, error) {
	if newPassword == "" && alias == "" {
		return Identity{}, errors.New("请填写新登录名或密码")
	}
	if newPassword != "" {
		if e := validatePassword(newPassword); e != nil {
			return Identity{}, e
		}
	} else {
		newPassword = current
	}
	if alias == "" {
		alias = a.Alias
	}
	alias, e := loginAlias(alias)
	if e != nil || !a.Owner && alias == OwnerID {
		return Identity{}, errAlias
	}
	verified, e := s.SignIn(a.Alias, current, "")
	if e != nil || verified.ID != a.ID || verified.Version != a.Version {
		return Identity{}, errSignIn
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	var version int64
	if s.db.QueryRow(`UPDATE bq_logins SET alias=?,salt=?,verifier=?,version=version+1 WHERE id=? AND version=? RETURNING version`, alias, salt, hashPassword(newPassword, salt), a.ID, a.Version).
		Scan(&version) !=
		nil {
		return Identity{}, errAlias
	}
	return s.ResolveLogin(a.ID, version)
}
