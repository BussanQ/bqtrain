package native

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const indexSchema = `
CREATE TABLE IF NOT EXISTS bq_terms(scope TEXT NOT NULL,term TEXT NOT NULL,postings TEXT NOT NULL,PRIMARY KEY(scope,term));
CREATE TRIGGER IF NOT EXISTS bq_clear_thread AFTER DELETE ON chat_threads BEGIN
 DELETE FROM bq_documents WHERE scope='threads/'||OLD.id;
 DELETE FROM bq_terms WHERE scope='threads/'||OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS bq_clear_project AFTER DELETE ON chat_projects BEGIN
 DELETE FROM bq_documents WHERE scope='projects/'||OLD.id;
 DELETE FROM bq_terms WHERE scope='projects/'||OLD.id;
END;
`

type knowledgeFile struct {
	name, text string
	raw        []byte
}

func decodeKnowledgeFile(ctx context.Context, name string, r io.Reader) (knowledgeFile, error) {
	bad := errors.New("请选择 8 MiB 以内的文档，提取正文不超过 1 MiB")
	raw, e := io.ReadAll(io.LimitReader(r, (8<<20)+1))
	if e != nil || len(raw) > 8<<20 {
		return knowledgeFile{}, bad
	}
	extName := name
	if !documentExtension(name) {
		extName = "document.txt"
	}
	text, e := extractDocumentText(ctx, extName, raw)
	if e != nil {
		return knowledgeFile{}, e
	}
	if len(text) > 1<<20 {
		return knowledgeFile{}, bad
	}
	return knowledgeFile{name, text, raw}, nil
}

// Random indexing: each chunk has a deterministic sparse signed context.
// A term's learned vector aggregates all its contexts within this one scope.
// Thus two different words can be similar through shared contexts alone.
const dims = 512

type vector [dims]float32

func (v *vector) add(key string, weight float32) {
	h := fnv.New64a()
	h.Write([]byte(key))
	x := h.Sum64()
	for range 8 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		if x&1 == 0 {
			v[(x>>1)%dims] += weight
		} else {
			v[(x>>1)%dims] -= weight
		}
	}
}
func (v *vector) normalize() {
	var sum float64
	for _, x := range v {
		sum += float64(x * x)
	}
	if sum > 0 {
		scale := float32(1 / math.Sqrt(sum))
		for i := range v {
			v[i] *= scale
		}
	}
}
func (v *vector) pack() []byte {
	b := make([]byte, 4*dims)
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return b
}
func (v *vector) cosine(b []byte) float64 {
	if len(b) != 4*dims {
		return 0
	}
	var score float64
	for i, x := range v {
		score += float64(x * math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
	}
	return min(1, score)
}
func terms(text string) []string {
	tokens := map[string]bool{}
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 && word.Len() <= 120 {
			tokens[word.String()] = true
		}
		word.Reset()
	}
	var prev rune
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.Is(unicode.Han, r):
			flush()
			tokens[string(r)] = true
			if prev != 0 {
				tokens[string([]rune{prev, r})] = true
			}
			prev = r
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word.WriteRune(r)
			prev = 0
		default:
			flush()
			prev = 0
		}
	}
	flush()
	keys := make([]string, 0, len(tokens))
	for k := range tokens {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func embed(tokens []string, contexts map[string]string) vector {
	var v vector
	for _, term := range tokens {
		docs := contexts[term]
		if docs == "" {
			continue
		}
		count := strings.Count(docs, ",") + 1
		weight := float32(1 / math.Sqrt(float64(count)))
		v.add("word:"+term, weight)
		if count <= 64 {
			for _, doc := range strings.Split(docs, ",") {
				v.add(doc, weight/float32(count))
			}
		}
	}
	v.normalize()
	return v
}
func reindex(ctx context.Context, tx *sql.Tx, scope string) error {
	chunks, e := rows(
		tx,
		"SELECT c.id,content FROM bq_chunks c JOIN bq_documents d ON d.id=c.doc WHERE d.scope=? LIMIT 2049",
		scope,
	)
	if e != nil {
		return e
	}
	if len(chunks) > 2048 {
		return errors.New("每个知识库最多 2048 个片段，请拆分知识库")
	}
	if _, e = tx.Exec("DELETE FROM bq_terms WHERE scope=?", scope); e != nil {
		return e
	}
	vocab := map[string][]string{}
	for _, ch := range chunks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tokens := terms(str(ch, "content"))
		ch["tokens"] = tokens
		for _, token := range tokens {
			vocab[token] = append(vocab[token], str(ch, "id"))
		}
		if len(vocab) > 50000 {
			return errors.New("词表超限，请拆分知识库")
		}
	}
	save, e := tx.Prepare("INSERT INTO bq_terms VALUES(?,?,?)")
	if e != nil {
		return e
	}
	defer save.Close()
	contexts := map[string]string{}
	for term, docs := range vocab {
		contexts[term] = strings.Join(docs, ",")
		if _, e = save.ExecContext(ctx, scope, term, contexts[term]); e != nil {
			return e
		}
	}
	for _, ch := range chunks {
		v := embed(ch["tokens"].([]string), contexts)
		if _, e = tx.ExecContext(ctx, "UPDATE bq_chunks SET embedding=? WHERE id=?", v.pack(), ch["id"]); e != nil {
			return e
		}
	}
	return nil
}

func scopeExists(db reader, scope string) bool {
	kind, id, _ := strings.Cut(scope, "/")
	table := map[string]string{"knowledge-bases": "bq_books", "threads": "chat_threads", "projects": "chat_projects"}[kind]
	if table == "" || id == "" {
		return false
	}
	_, e := one(db, "SELECT id FROM "+table+" WHERE id=?", id)
	return e == nil
}
func searchScopes(m M) []string {
	if id := str(m, "kb_id"); id != "" {
		return []string{"knowledge-bases/" + id}
	}
	var scopes []string
	if id := str(m, "thread_id"); id != "" {
		scopes = append(scopes, "threads/"+id)
	}
	if id := str(m, "project_id"); id != "" {
		scopes = append(scopes, "projects/"+id)
	}
	return scopes
}
func (s *Service) retrieve(ctx context.Context, m M, budget int) ([]M, error) {
	query := strings.TrimSpace(str(m, "query"))
	scopes := searchScopes(m)
	if query == "" || len(query) > 4096 || len(scopes) == 0 {
		return nil, errors.New("请指定检索范围并输入有效的问题")
	}
	if id := str(m, "kb_id"); id != "" {
		s.syncDueSources(ctx, "knowledge-bases/"+id)
	} else if id := str(m, "project_id"); id != "" {
		s.syncDueProjectLinks(ctx, id)
	}
	tokens := terms(query)
	if len(tokens) > 256 {
		tokens = tokens[:256]
	}
	k := num(m, "top_k")
	if k <= 0 {
		k = num(m, "default_top_k")
	}
	if k <= 0 {
		k = 5
	}
	threshold, _ := m["min_score"].(float64)
	if m["min_score"] == nil {
		threshold, _ = m["autoinject_min_score"].(float64)
	}
	cfg := obj(s.get(embeddingSetting, nil))
	semantic := m["mode"] != "lexical" && str(cfg, "id") != ""
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	hits := []M{}
	if project, thread := str(m, "project_id"), str(m, "thread_id"); project != "" && thread != "" &&
		str(m, "kb_id") == "" {
		var linked bool
		if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chat_threads WHERE id=? AND project_id=?)", thread, project).Scan(&linked); e != nil ||
			!linked {
			return nil, errors.New("对话已不属于该项目，请刷新后重新选择检索范围")
		}
	}
	for _, scope := range scopes {
		if !scopeExists(tx, scope) {
			return nil, errors.New("关联的知识库、会话或项目不存在")
		}
		contexts := map[string]string{}
		for _, token := range tokens {
			var docs string
			e = tx.QueryRowContext(ctx, "SELECT postings FROM bq_terms WHERE scope=? AND term=?", scope, token).
				Scan(&docs)
			if e != nil && e != sql.ErrNoRows {
				return nil, e
			}
			contexts[token] = docs
		}
		v := embed(tokens, contexts)
		chunks, e := rows(tx, `SELECT c.id chunkId,d.id documentId,filename,content text,embedding,
        s.doc IS NOT NULL downloadable,x.value semantic FROM bq_chunks c JOIN bq_documents d ON d.id=c.doc
        LEFT JOIN bq_project_sources s ON s.doc=d.id
        LEFT JOIN bq_semantic_vectors x ON x.chunk=c.id AND x.model=? WHERE d.scope=? ORDER BY c.rowid`, cfg["id"], scope)
		if e != nil {
			return nil, e
		}
		for _, ch := range chunks {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			blob, _ := ch["embedding"].([]byte)
			delete(ch, "embedding")
			if !semantic {
				delete(ch, "semantic")
			}
			ch["downloadable"] = num(ch, "downloadable") == 1
			score := v.cosine(blob)
			if m["mode"] == "hybrid" || m["mode"] == "lexical" {
				matches := 0
				for _, term := range tokens {
					if strings.Contains(contexts[term], str(ch, "chunkId")) {
						matches++
					}
				}
				lexical := float64(matches) / float64(max(1, len(tokens)))
				if semantic || m["mode"] == "lexical" {
					score = lexical
				} else {
					score = .7*score + .3*lexical
				}
			}
			if semantic || score > 0 && score >= threshold {
				ch["score"] = score
				hits = append(hits, ch)
			}
		}
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if semantic {
		hits, e = s.semanticHits(ctx, cfg, query, hits, m["mode"] == "hybrid", threshold)
		if e != nil {
			return nil, e
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i]["score"].(float64) > hits[j]["score"].(float64) })
	return boundedRefs(hits[:min(len(hits), k, 20)], budget), nil
}
func boundedRefs(hits []M, budget int) []M {
	out := []M{}
	for _, hit := range hits {
		hit["citationId"] = len(out) + 1
		text := str(hit, "text")
		hit["text"] = ""
		if len(encode(hit)) >= budget {
			continue
		}
		runes := []rune(text)
		lo, hi := 0, min(len(runes), budget)
		for lo < hi {
			mid := (lo + hi + 1) / 2
			hit["text"] = string(runes[:mid])
			if len(encode(hit)) <= budget {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		hit["text"] = string(runes[:lo])
		budget -= len(encode(hit)) + 1
		out = append(out, hit)
	}
	return out
}
func (s *Service) knowledge(r *http.Request, path string, m M) (any, error) {
	ctx := r.Context()
	parts := strings.Split(path, "/")
	method := r.Method
	switch path {
	case "ocr":
		return s.ocrHTTP(r)
	case "server-source-folders":
		folders := []M{}
		for _, folder := range s.sourceFolders() {
			delete(folder, "path")
			folders = append(folders, folder)
		}
		slices.SortFunc(
			folders,
			func(a, b M) int { return strings.Compare(str(a, "displayName"), str(b, "displayName")) },
		)
		return M{"folders": folders}, nil
	case "linked-folders":
		kind := "knowledge-bases/"
		if r.URL.Query().Get("scope_type") == "project" {
			kind = "projects/"
		}
		return s.sourceList(ctx, kind+r.URL.Query().Get("scope_id"))
	case "reembed", "reembed/cancel":
		return s.reembed(r, path)
	case "search":
		budget := num(m, "budget_bytes")
		if budget <= 0 || budget > 16384 {
			budget = 16384
		}
		hits, e := s.retrieve(ctx, m, budget)
		return M{"results": hits}, e
	case "extract-text":
		doc, e := s.readDocument(r)
		return M{"text": doc.text, "truncated": false}, e
	case "knowledge-bases":
		if method == "GET" {
			books, e := rows(
				s.db,
				`SELECT k.*,count(d.id) documentCount,count(d.id) indexedCount FROM bq_books k LEFT JOIN bq_documents d ON d.scope='knowledge-bases/'||k.id GROUP BY k.id ORDER BY k.createdAt DESC`,
			)
			return M{"ragAvailable": true, "native": true, "knowledgeBases": books}, e
		}
	}
	if len(parts) == 3 && (parts[0] == "projects" || parts[0] == "knowledge-bases") &&
		(parts[2] == "linked-folders" || parts[2] == "server-linked-folders") &&
		method == "POST" {
		return s.addSourceLink(ctx, parts[0], parts[1], m)
	}
	if len(parts) >= 2 && parts[0] == "linked-folders" &&
		(strings.HasPrefix(parts[1], "bqf-") || strings.HasPrefix(parts[1], "bqfb-")) {
		return s.projectLinkAction(ctx, method, parts, m)
	}
	if len(parts) == 3 && parts[0] == "documents" && parts[2] == "file-url" && method == "GET" {
		return s.projectDocumentURL(parts[1])
	}
	var doc knowledgeFile
	var e error
	if len(parts) == 3 && (parts[0] == "projects" || parts[0] == "knowledge-bases") && parts[2] == "documents" &&
		method == "GET" {
		s.syncDueSources(ctx, parts[0]+"/"+parts[1])
	}
	if len(parts) == 3 && parts[2] == "documents" && method == "POST" {
		doc, e = s.readDocument(r)
		if e != nil {
			return nil, e
		}
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if parts[0] == "knowledge-bases" && (len(parts) == 1 && method == "POST" || len(parts) == 2 && method == "PATCH") {
		title := strings.TrimSpace(str(m, "name"))
		if title == "" || len(title) > 512 {
			return nil, errors.New("请填写知识库名称")
		}
		id := "bqk-" + randomID()
		if method == "POST" {
			_, e = tx.Exec("INSERT INTO bq_books VALUES(?,?,?,?)", id, title, str(m, "description"), now())
		} else {
			id = parts[1]
			if !scopeExists(tx, path) {
				return nil, errors.New("知识库不存在")
			}
			_, e = tx.Exec("UPDATE bq_books SET name=?,description=? WHERE id=?", title, str(m, "description"), id)
		}
		if e != nil {
			return nil, e
		}
		return M{"id": id}, tx.Commit()
	}
	if len(parts) == 2 && method == "DELETE" {
		resource := path
		switch parts[0] {
		case "knowledge-bases":
			for _, q := range []string{"DELETE FROM bq_documents WHERE scope=?", "DELETE FROM bq_terms WHERE scope=?", "DELETE FROM bq_books WHERE 'knowledge-bases/'||id=?"} {
				if _, e = tx.Exec(q, path); e != nil {
					return nil, e
				}
			}
		case "documents":
			var linked bool
			if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM bq_project_sources WHERE doc=? AND COALESCE(link,book_link) IS NOT NULL)", parts[1]).Scan(&linked); e != nil {
				return nil, e
			}
			if linked {
				return nil, errors.New("请从关联目录移除索引，原文件会保留")
			}
			var scope string
			if e = tx.QueryRow("SELECT scope FROM bq_documents WHERE id=?", parts[1]).Scan(&scope); e != nil {
				return nil, e
			}
			if _, e = tx.Exec("DELETE FROM bq_documents WHERE id=?", parts[1]); e != nil {
				return nil, e
			}
			resource = scope
			if e = reindex(ctx, tx, scope); e != nil {
				return nil, e
			}
		default:
			return nil, errors.New("无效的删除操作")
		}
		if e = tx.Commit(); e == nil {
			s.revoke(resource)
		}
		return M{"ok": true}, e
	}
	if len(parts) != 3 || parts[2] != "documents" {
		return nil, errors.New("此知识库操作不可用")
	}
	scope := strings.Join(parts[:2], "/")
	if !scopeExists(tx, scope) {
		return nil, errors.New("文档目标不存在")
	}
	field := map[string]string{"knowledge-bases": "kbId", "threads": "threadId", "projects": "projectId"}[parts[0]]
	if method == "GET" {
		docs, e := rows(
			tx,
			"SELECT d.id,filename,createdAt,count(c.id) numChunks,'completed' status,COALESCE(s.link,s.book_link) IS NOT NULL managed,s.doc IS NOT NULL downloadable FROM bq_documents d JOIN bq_chunks c ON c.doc=d.id LEFT JOIN bq_project_sources s ON s.doc=d.id WHERE scope=? GROUP BY d.id ORDER BY createdAt DESC",
			scope,
		)
		for _, doc := range docs {
			doc[field] = parts[1]
			doc["managed"] = num(doc, "managed") == 1
			doc["downloadable"] = num(doc, "downloadable") == 1
		}
		return M{"documents": docs}, e
	}
	if method != "POST" {
		return nil, errors.New("无效的文档操作")
	}
	id, chunks, e := putKnowledgeDocument(ctx, tx, scope, doc.name, doc.text)
	if e != nil {
		return nil, e
	}
	if parts[0] == "projects" || parts[0] == "knowledge-bases" {
		if _, e = tx.Exec("INSERT INTO bq_project_sources(doc,original) VALUES(?,?)", id, doc.raw); e != nil {
			return nil, e
		}
	}
	if e = reindex(ctx, tx, scope); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e == nil {
		s.revoke(scope)
	}
	return M{"id": id, field: parts[1], "filename": doc.name, "status": "completed", "numChunks": chunks}, e
}

func putKnowledgeDocument(ctx context.Context, tx *sql.Tx, scope, name, text string) (string, int, error) {
	var e error
	id := "bqd-" + randomID()
	if _, e = tx.Exec("INSERT OR REPLACE INTO bq_documents VALUES(?,?,?,?)", id, scope, name, now()); e != nil {
		return "", 0, e
	}
	chunks := 0
	for runes := []rune(text); len(runes) > 0; {
		end := min(560, len(runes))
		if end < len(runes) {
			if at := slices.Index(runes[420:end], '\n'); at >= 0 {
				end = 421 + at
			}
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO bq_chunks VALUES(?,?,?,zeroblob(0))", randomID()[:16], id, string(runes[:end])); e != nil {
			return "", 0, e
		}
		chunks++
		if end == len(runes) {
			break
		}
		runes = runes[end-64:]
	}

	return id, chunks, nil
}
