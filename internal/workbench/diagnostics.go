package workbench

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/hostenv"
)

// Keep the on-disk journal independent from the web request log and
// from user content (conversations, API payloads and training samples).
const (
	logDirectory    = "runtime-logs"
	logSize         = 2 << 20
	logRetain       = 4
	logRecent       = 3000
	logChunk        = 256
	maxArchiveBytes = 10 << 20
)

var logName = regexp.MustCompile(
	`^bq-(service|engine|training|media|export)-[0-9]{8}T[0-9]{6}\.[0-9]{9}-[a-f0-9]{16}\.log$`,
)
var logChannels = []string{"service", "engine", "training", "media", "export"}

type logStream struct {
	filename string
	file     *os.File
	size     int64
	lines    []string
	seq      int
}
type journal struct {
	sync.Mutex
	session, path            string
	dir                      *os.Root
	channels                 map[string]*logStream
	disabled, closed, failed bool
}

func openJournal(root string) *journal {
	var raw [8]byte
	rand.Read(raw[:])
	j := &journal{
		session:  hex.EncodeToString(raw[:]),
		path:     filepath.Join(root, logDirectory),
		channels: map[string]*logStream{},
		disabled: os.Getenv("BQTRAIN_NO_FILE_LOG") == "1",
	}
	for _, name := range logChannels {
		j.channels[name] = &logStream{}
	}
	if j.disabled {
		return j
	}
	if err := os.Mkdir(j.path, 0700); err != nil && !os.IsExist(err) {
		j.failed = true
		return j
	}
	if st, e := os.Lstat(j.path); e != nil || !st.IsDir() {
		j.failed = true
		return j
	}
	dir, e := os.OpenRoot(j.path)
	if e != nil {
		j.failed = true
		return j
	}
	j.dir = dir
	return j
}

func (j *journal) close() {
	j.Lock()
	defer j.Unlock()
	if j.closed {
		return
	}
	j.closed = true
	for _, s := range j.channels {
		if s.file != nil {
			_ = s.file.Close()
		}
	}
	if j.dir != nil {
		_ = j.dir.Close()
	}
}

func (j *journal) files() []string {
	if j.dir == nil {
		return nil
	}
	dir, e := j.dir.Open(".")
	if e != nil {
		return nil
	}
	defer dir.Close()
	entries, e := dir.ReadDir(-1)
	if e != nil {
		return nil
	}
	files := []string{}
	for _, v := range entries {
		if logName.MatchString(v.Name()) && v.Type().IsRegular() {
			files = append(files, v.Name())
		}
	}
	slices.Sort(files)
	slices.Reverse(files)
	return files
}
func (j *journal) rotate(key string, stream *logStream) {
	if stream.file != nil {
		_ = stream.file.Close()
		stream.file = nil
	}
	name := "bq-" + key + "-" + time.Now().UTC().Format("20060102T150405.000000000") + "-" + j.session + ".log"
	file, e := j.dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		j.failed = true
		return
	}
	stream.file, stream.size, stream.filename = file, 0, name
	count := 1
	for _, prior := range j.files() {
		if prior == name || !strings.HasPrefix(prior, "bq-"+key+"-") {
			continue
		}
		if count >= logRetain {
			_ = j.dir.Remove(prior)
		}
		count++
	}
}

func (j *journal) write(key, text string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	s := j.channels[key]
	if s == nil || j.closed {
		return
	}
	for line := range strings.Lines(text) {
		line = hostenv.SafeLine(line)
		if line == "" {
			continue
		}
		line = time.Now().Format("2006-01-02 15:04:05.000") + "  " + line
		s.lines = append(s.lines, line)
		s.seq++
		if len(s.lines) > logRecent {
			s.lines = slices.Clone(s.lines[logChunk:])
		}
		if j.dir == nil || j.failed {
			continue
		}
		if s.file == nil || s.size+int64(len(line)+1) > logSize {
			j.rotate(key, s)
		}
		if s.file != nil {
			n, err := io.WriteString(s.file, line+"\n")
			if err != nil {
				j.failed = true
			}
			s.size += int64(n)
		}
	}
}

// Only a generated leaf name can be opened. Always reapply current
// redaction rules, including to files produced by an earlier release.
func (j *journal) tail(name string, limit int64) (string, bool, error) {
	if j.dir == nil || !logName.MatchString(name) {
		return "", false, os.ErrNotExist
	}
	st, err := j.dir.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return "", false, os.ErrNotExist
	}
	f, err := j.dir.Open(name)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) || !opened.Mode().IsRegular() || !singleLink(f, opened) {
		return "", false, os.ErrPermission
	}
	skipped := opened.Size() > limit
	if skipped {
		if _, err = f.Seek(opened.Size()-limit, io.SeekStart); err != nil {
			return "", false, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", false, err
	}
	if skipped {
		_, data, _ = bytes.Cut(data, []byte{'\n'})
	}
	var result strings.Builder
	for line := range strings.Lines(string(data)) {
		if safe := hostenv.SafeLine(line); safe != "" {
			result.WriteString(safe)
			result.WriteByte('\n')
		}
	}
	return result.String(), skipped, nil
}

func (j *journal) snapshot(key, session string, after int) (M, error) {
	j.Lock()
	defer j.Unlock()
	if j.closed {
		return nil, os.ErrClosed
	}
	if key == "" {
		key = "service"
	}
	items := []M{}
	active := map[string]bool{}
	result := M{"session": j.session, "disabled": j.disabled, "failed": j.failed, "source": key, "directory": j.path}
	for _, name := range logChannels {
		s := j.channels[name]
		active[s.filename] = true
		items = append(items, M{"id": name, "file": s.filename, "current": true, "count": s.seq})
	}
	for _, file := range j.files() {
		if !active[file] {
			items = append(items, M{"id": file, "file": file, "current": false})
		}
	}
	result["sources"] = items
	if s := j.channels[key]; s != nil {
		first := s.seq - len(s.lines)
		if after < 0 || after > s.seq || session != j.session {
			after = 0
		}
		if after == 0 {
			after = max(0, s.seq-1200)
			result["replace"] = true
		}
		if after < first {
			result["skipped"] = first - after
			after = first
		}
		end := min(s.seq, after+logChunk)
		result["lines"] = append([]string{}, s.lines[after-first:end-first]...)
		result["next"] = end
		result["more"] = end < s.seq
		result["file"] = s.filename
		result["current"] = true
	} else {
		content, skipped, err := j.tail(key, 512<<10)
		if err != nil {
			return nil, err
		}
		result["lines"] = strings.Split(strings.TrimSuffix(content, "\n"), "\n")
		result["file"] = key
		result["truncated"] = skipped
		result["current"] = false
		result["replace"] = true
	}
	return result, nil
}

func (j *journal) archive() ([]byte, error) {
	j.Lock()
	defer j.Unlock()
	if j.closed {
		return nil, os.ErrClosed
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	remaining := maxArchiveBytes
	notes := []string{"BQTrain · 诊断日志", "导出时会再次遮蔽常见凭据。请在分享前检查路径、模型名称和私人内容。"}
	store := func(name, body string) error {
		if len(body) > remaining {
			notes = append(notes, "已省略 "+name)
			return nil
		}
		dest, err := z.Create(name)
		if err != nil {
			return err
		}
		remaining -= len(body)
		_, err = io.WriteString(dest, body)
		return err
	}
	current := map[string]bool{}
	for _, name := range logChannels {
		s := j.channels[name]
		if len(s.lines) == 0 {
			continue
		}
		current[s.filename] = true
		var data strings.Builder
		for _, line := range s.lines {
			data.WriteString(hostenv.SafeLine(line))
			data.WriteByte('\n')
		}
		body := data.String()
		if len(body) > 1<<20 {
			_, body, _ = strings.Cut(body[len(body)-(1<<20):], "\n")
		}
		if s.seq > strings.Count(body, "\n") {
			notes = append(notes, "当前 "+name+" 仅保留最近的行")
		}
		if err := store("current/"+name+".log", body); err != nil {
			return nil, err
		}
	}
	for _, name := range j.files() {
		if current[name] {
			continue
		}
		data, skipped, err := j.tail(name, 512<<10)
		if err != nil {
			notes = append(notes, "无法读取 "+name)
			continue
		}
		if skipped {
			notes = append(notes, "仅保留最近的行 "+name)
		}
		if err = store("history/"+name, data); err != nil {
			return nil, err
		}
	}
	out, err := z.Create("README.txt")
	if err != nil {
		return nil, err
	}
	if _, err = io.WriteString(out, strings.Join(notes, "\n")+"\n"); err != nil {
		return nil, err
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func (b *Workbench) diagnostics(w http.ResponseWriter, r *http.Request, archive bool) {
	if r.Method != "GET" || b.journal == nil {
		fail(w, 405, errors.New("不可用的诊断请求"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if archive {
		data, err := b.journal.archive()
		if err != nil {
			fail(w, 500, errors.New("无法打包诊断日志"))
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="bqtrain-logs.zip"`)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		_, _ = w.Write(data)
		return
	}
	q := r.URL.Query()
	after, _ := strconv.Atoi(q.Get("after"))
	out, err := b.journal.snapshot(q.Get("source"), q.Get("session"), after)
	if err != nil {
		fail(w, 404, errors.New("找不到日志文件，或文件不可读"))
		return
	}
	reply(w, http.StatusOK, out)
}
