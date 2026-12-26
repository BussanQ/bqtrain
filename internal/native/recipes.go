package native

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// Recipe definitions and summaries use the existing owner database so upgrades
// don't require importing, reserializing or resetting somebody's workspace.
const recipeSchema = `
CREATE TABLE IF NOT EXISTS data_recipes (
 id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL, payload_json TEXT NOT NULL,
 learning_recipe_id TEXT, learning_recipe_title TEXT, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS data_recipe_tombstones (id TEXT PRIMARY KEY NOT NULL, deleted_at INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_recipe_executions (
 id TEXT PRIMARY KEY NOT NULL, recipe_id TEXT NOT NULL REFERENCES data_recipes(id) ON DELETE CASCADE,
 created_at INTEGER NOT NULL, record_json TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_data_recipe_executions_recipe ON data_recipe_executions(recipe_id,created_at);
CREATE TABLE IF NOT EXISTS bq_recipe_staging(id TEXT PRIMARY KEY, identity TEXT NOT NULL);
`

type recipeState struct {
	mu        sync.Mutex
	busy      atomic.Bool
	current   *recipeJob
	downloads map[string]recipeDownload
}

func (s *Service) initRecipes() error {
	s.recipes.downloads = map[string]recipeDownload{}
	if _, err := s.db.Exec(recipeSchema); err != nil {
		return err
	}
	if err := s.recoverRecipeOutputs(); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE data_recipe_executions SET record_json=json_remove(json_set(record_json,'$.status','error','$.stage','生成中断','$.error','应用在生成完成前已退出','$.finished_at',?),'$.approvals')
 WHERE json_valid(record_json) AND json_extract(record_json,'$.bqNative')=1 AND json_extract(record_json,'$.status') IN ('created','pending','active','cancelling')`, float64(now())/1000)
	return err
}

func (s *Service) recipesBusy() bool { return s.recipes.busy.Load() }

func recipeFailure(w http.ResponseWriter, status int, message string) (any, error) {
	fail(w, status, errors.New(message))
	return nil, sent
}

const recipeQuery = `SELECT id, name, payload_json, learning_recipe_id learningRecipeId, learning_recipe_title learningRecipeTitle,
 created_at createdAt, updated_at updatedAt FROM data_recipes`

var errRecipeMissing = errors.New("找不到配方或运行记录")
var errRecipeConflict = errors.New("配方已更新，请刷新或另存副本")
var errRecipeGone = errors.New("配方已删除，请另存副本")

func (s *Service) recipeHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	if strings.HasPrefix(p, "seed/") {
		return s.recipeSeedHTTP(w, r, strings.TrimPrefix(p, "seed/"), m)
	}
	if p == "recipes" || strings.HasPrefix(p, "recipes/") {
		result, err := s.recipeLibrary(r.Method, p, m)
		switch err {
		case errRecipeMissing:
			return recipeFailure(w, 404, err.Error())
		case errRecipeConflict:
			return recipeFailure(w, 409, err.Error())
		case errRecipeGone:
			return recipeFailure(w, 410, err.Error())
		}
		return result, err
	}
	return s.recipeJobHTTP(w, r, p, m)
}

func (s *Service) recipeLibrary(method, p string, m M) (any, error) {
	fields := strings.Split(p, "/")
	if p == "recipes" && method == "GET" {
		recipes, err := rows(s.db, recipeQuery+" ORDER BY updated_at DESC,id")
		return M{"recipes": recipes}, err
	}
	if p == "recipes/import" && method == "POST" {
		return s.importRecipes(m)
	}
	if len(fields) < 2 || !recipeID(fields[1]) {
		return nil, errRecipeMissing
	}
	id := fields[1]
	if len(fields) == 2 && method == "GET" {
		rs, err := rows(s.db, recipeQuery+" WHERE id=?", id)
		if err != nil {
			return nil, err
		}
		if len(rs) == 0 {
			return nil, errRecipeMissing
		}
		return rs[0], nil
	}
	if len(fields) == 3 && fields[2] == "executions" && method == "GET" {
		rs, err := rows(s.db, "SELECT record_json FROM data_recipe_executions WHERE recipe_id=? ORDER BY created_at DESC,id", id)
		executions := make([]any, len(rs))
		for i, r := range rs {
			executions[i] = r["record"]
		}
		return M{"executions": executions}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var result any
	switch {
	case len(fields) == 2 && method == "PUT":
		if id != str(m, "id") {
			return nil, errors.New("配方标识不一致")
		}
		_, err = writeRecipe(tx, m, false)
		if err == nil {
			result, err = one(tx, recipeQuery+" WHERE id=?", id)
		}
	case len(fields) == 2 && method == "DELETE":
		if _, err = tx.Exec("DELETE FROM data_recipes WHERE id=?", id); err == nil {
			_, err = tx.Exec("INSERT OR IGNORE INTO data_recipe_tombstones(id,deleted_at) VALUES(?,?)", id, now())
		}
		result = M{"deleted": true}
	case len(fields) == 4 && fields[2] == "executions" && method == "PUT":
		if m["bqNative"] == true {
			return nil, errors.New("本机任务由生成服务保存")
		}
		if id != str(m, "recipeId") || fields[3] != str(m, "id") {
			return nil, errors.New("运行记录标识不一致")
		}
		_, err = writeExecution(tx, m, false)
		result = M{"saved": true}
	default:
		return nil, errRecipeMissing
	}
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func recipeID(id string) bool {
	return id != "" && utf8.RuneCountInString(id) <= 128 && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "/\\\x00\r\n") && id != "." && id != ".."
}

func recipeTime(m M, k string) bool {
	switch m[k].(type) {
	case float64, int, int64:
	default:
		return false
	}
	n := num(m, k)
	v, decimal := m[k].(float64)
	return m[k] != nil && n >= 0 && n <= 9007199254740991 && (!decimal || v == float64(n))
}

// A write transaction takes SQLite's immediate lock before checking versions,
// so a concurrent editor cannot replace a definition between read and write.
func writeRecipe(tx *sql.Tx, m M, importing bool) (bool, error) {
	id := str(m, "id")
	name := strings.TrimSpace(str(m, "name"))
	payload, ok := m["payload"].(M)
	if !recipeID(id) || name == "" || utf8.RuneCountInString(name) > 10000 || !ok || !recipeTime(m, "createdAt") || !recipeTime(m, "updatedAt") {
		return false, errors.New("配方名称、标识、时间或内容无效")
	}
	for key, limit := range map[string]int{"learningRecipeId": 128, "learningRecipeTitle": 10000} {
		if v, ok := m[key].(string); m[key] != nil && (!ok || utf8.RuneCountInString(v) > limit) {
			return false, errors.New("配方模板标识或名称无效")
		}
	}
	bases := list(m["alsoBaseUpdatedAt"])
	if len(bases) > 500 || m["alsoBaseUpdatedAt"] != nil && bases == nil {
		return false, errors.New("配方的历史版本列表无效")
	}
	for _, v := range bases {
		if !recipeTime(M{"value": v}, "value") {
			return false, errors.New("配方的历史版本时间无效")
		}
	}
	if recipeHasSecrets(payload) {
		return false, errors.New("请移除配方中的明文密钥，改用 api_key_env")
	}
	var deleted bool
	var previous sql.NullInt64
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM data_recipe_tombstones WHERE id=?),(SELECT updated_at FROM data_recipes WHERE id=?)`, id, id).Scan(&deleted, &previous); err != nil {
		return false, err
	}
	if importing && (deleted || previous.Valid) {
		return false, nil
	}
	if deleted {
		return false, errRecipeGone
	}
	updated := num(m, "updatedAt")
	if previous.Valid {
		if m["baseUpdatedAt"] != nil {
			matches := recipeTime(m, "baseUpdatedAt") && num(m, "baseUpdatedAt") == int(previous.Int64)
			for _, v := range bases {
				if v == float64(previous.Int64) {
					matches = true
				}
			}
			if !matches {
				return false, errRecipeConflict
			}
		}
		updated = max(updated, int(previous.Int64)+1)
	}
	_, err := tx.Exec(`INSERT INTO data_recipes(id,name,payload_json,learning_recipe_id,learning_recipe_title,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,payload_json=excluded.payload_json,
 learning_recipe_id=excluded.learning_recipe_id,learning_recipe_title=excluded.learning_recipe_title,updated_at=excluded.updated_at`,
		id, name, encode(payload), m["learningRecipeId"], m["learningRecipeTitle"], num(m, "createdAt"), updated)
	return err == nil, err
}

func recipeHasSecrets(x any) bool {
	switch v := x.(type) {
	case M:
		for k, a := range v {
			switch strings.ToLower(strings.ReplaceAll(k, "-", "_")) {
			case "apikey", "api_key", "token", "access_token", "hf_token", "password", "authorization", "cookie", "x_api_key":
				if strings.TrimSpace(str(v, k)) != "" {
					return true
				}
			}
			if recipeHasSecrets(a) {
				return true
			}
		}
	case []any:
		for _, a := range v {
			if recipeHasSecrets(a) {
				return true
			}
		}
	}
	return false
}

func recipeTerminal(status string) bool {
	return status == "completed" || status == "error" || status == "cancelled"
}

func writeExecution(tx *sql.Tx, m M, importing bool) (bool, error) {
	id, recipe := str(m, "id"), str(m, "recipeId")
	if !recipeID(id) || !recipeID(recipe) || !recipeTime(m, "createdAt") || recipeHasSecrets(m) {
		return false, errors.New("运行记录无效或含有密钥")
	}
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM data_recipes WHERE id=?)", recipe).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		if importing {
			return false, nil
		}
		return false, errRecipeMissing
	}
	prev, err := rows(tx, "SELECT recipe_id,record_json FROM data_recipe_executions WHERE id=?", id)
	if err != nil {
		return false, err
	}
	if len(prev) > 0 {
		if importing {
			return false, nil
		}
		if prev[0]["recipe_id"] != recipe {
			return false, errRecipeMissing
		}
		old := obj(prev[0]["record"])
		if old["bqNative"] == true && m["bqNative"] != true {
			return false, nil
		}
		before, after := num(old, "lastEventId"), num(m, "lastEventId")
		if before > after || recipeTerminal(str(old, "status")) && !recipeTerminal(str(m, "status")) || before == after && old["analysis"] != nil && m["analysis"] == nil {
			return false, nil
		}
	}
	_, err = tx.Exec(`INSERT INTO data_recipe_executions(id,recipe_id,created_at,record_json) VALUES(?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET record_json=excluded.record_json`, id, recipe, num(m, "createdAt"), encode(m))
	return err == nil, err
}

func (s *Service) importRecipes(m M) (M, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result := M{}
	for _, key := range []string{"recipes", "executions"} {
		batch := list(m[key])
		put, limit := writeRecipe, 10000
		if key == "executions" {
			put, limit = writeExecution, 50000
		}
		if len(batch) > limit || m[key] != nil && batch == nil {
			return nil, errors.New("导入集合格式或数量无效")
		}
		count := 0
		for _, entry := range batch {
			ok, err := put(tx, obj(entry), true)
			if err != nil {
				return nil, err
			}
			if ok {
				count++
			}
		}
		result[key] = count
	}
	return result, tx.Commit()
}
