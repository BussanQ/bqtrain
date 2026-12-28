package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	mediaPictureMax = 96 << 20
	mediaSoundMax   = 256 << 20
	mediaVideoMax   = 512 << 20
	mediaJSONMax    = 8 << 20
)

var mediaID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var transcriptID = regexp.MustCompile("^[a-f0-9]{32}$")

type mediaArea struct {
	location, subdir, ext, mime string
	limit                       int64
}

var mediaAreas = map[string]mediaArea{
	"image":      {"images", "", ".png", "image/png", mediaPictureMax},
	"video":      {"videos", "", ".mp4", "video/mp4", mediaVideoMax},
	"audio":      {"audio", "", ".wav", "audio/wav", mediaSoundMax},
	"voice":      {"audio", "voices", ".wav", "audio/wav", mediaSoundMax},
	"input":      {"audio", "inputs", ".wav", "audio/wav", mediaSoundMax},
	"transcript": {"transcripts", "", ".json", "application/json", mediaJSONMax},
}

var errMediaMissing = errors.New("媒体不存在或文件不完整")
var errMediaSize = errors.New("媒体文件超过大小限制或内容为空")

// All location changes, flag edits and publication of media pairs share the
// files lock. Readers release it once they own a file handle.
func (s *Service) mediaRoot(kind string, write bool) (*os.Root, error) {
	a, ok := mediaAreas[kind]
	if !ok {
		return nil, errMediaMissing
	}
	if kind == "transcript" {
		return s.openDataFolder(filepath.Join(s.dataDir, a.location), write)
	}
	dir, err := s.libraryDir(a.location, write)
	if err != nil || a.subdir == "" {
		return dir, err
	}
	defer dir.Close()
	if write {
		if err = dir.Mkdir(a.subdir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	st, err := dir.Lstat(a.subdir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errMediaMissing
	}
	return dir.OpenRoot(a.subdir)
}

func openMediaFile(root *os.Root, name string, limit int64) (*os.File, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit || st.Size() == 0 {
		return nil, errMediaMissing
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	if actual, e := f.Stat(); e != nil || !os.SameFile(st, actual) || !privatePartialHandle(f) {
		f.Close()
		return nil, errMediaMissing
	}
	return f, nil
}

func mediaRead(src io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(src, limit+1))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || int64(len(b)) > limit {
		return nil, errMediaSize
	}
	return b, nil
}

func mediaJSON(root *os.Root, name string) (M, error) {
	f, err := openMediaFile(root, name, mediaJSONMax)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := mediaRead(f, mediaJSONMax)
	if err != nil {
		return nil, err
	}
	var v M
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &v) != nil || v == nil {
		return nil, errMediaMissing
	}
	return v, nil
}

func mediaAtomic(root *os.Root, name string, src io.Reader, limit int64) error {
	temp := ".media-" + randomID()
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	n, copyErr := io.Copy(f, io.LimitReader(src, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n == 0 || n > limit {
		return errMediaSize
	}
	return root.Rename(temp, name)
}

func writeMediaJSON(root *os.Root, name string, m M) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return mediaAtomic(root, name, bytes.NewReader(data), mediaJSONMax)
}

// Keep the recipe in a standard PNG text chunk so that moving or downloading
// the image preserves its generation parameters. Older files use Latin-1
// tEXt with ASCII-escaped JSON. We write uncompressed UTF-8 iTXt.
func pngMediaSource(src io.Reader, meta M) (io.Reader, error) {
	var header [33]byte
	if _, err := io.ReadFull(src, header[:]); err != nil || string(header[:8]) != "\x89PNG\r\n\x1a\n" ||
		string(header[8:16]) != "\x00\x00\x00\rIHDR" {
		return nil, errors.New("图片必须为有效的 PNG 文件")
	}
	chunk := []byte("iTXtbqtrain\x00\x00\x00\x00\x00")
	body, err := json.Marshal(meta)
	chunk = append(chunk, body...)
	if err != nil || len(chunk) > 1<<20 {
		return nil, errors.New("图片参数无效或过长")
	}
	var dest bytes.Buffer
	dest.Write(header[:])
	binary.Write(&dest, binary.BigEndian, uint32(len(chunk)-4))
	dest.Write(chunk)
	binary.Write(&dest, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return io.MultiReader(&dest, src), nil
}

func readPNGMedia(src io.Reader) (M, error) {
	r := io.LimitReader(src, 2<<20)
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || string(header[:]) != "\x89PNG\r\n\x1a\n" {
		return nil, errMediaMissing
	}
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, errMediaMissing
		}
		n, kind := binary.BigEndian.Uint32(header[:4]), string(header[4:])
		if n > 1<<20 || kind == "IDAT" || kind == "IEND" {
			return nil, errMediaMissing
		}
		if kind != "iTXt" && kind != "tEXt" {
			if _, err := io.CopyN(io.Discard, r, int64(n)+4); err != nil {
				return nil, errMediaMissing
			}
			continue
		}
		buf := make([]byte, int(n)+4)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, errMediaMissing
		}
		prefix := "bqtrain\x00"
		if bytes.HasPrefix(buf[:n], []byte("unsloth\x00")) {
			prefix = "unsloth\x00"
		}
		if kind == "iTXt" {
			prefix += "\x00\x00\x00\x00"
		}
		if !bytes.HasPrefix(buf[:n], []byte(prefix)) {
			continue
		}
		checksum := crc32.Update(crc32.ChecksumIEEE(header[4:]), crc32.IEEETable, buf[:n])
		var meta M
		if binary.BigEndian.Uint32(buf[n:]) != checksum || json.Unmarshal(buf[len(prefix):n], &meta) != nil ||
			meta == nil {
			return nil, errMediaMissing
		}
		return meta, nil
	}
}

func mediaFlags(dir *os.Root) (M, error) {
	doc, err := mediaJSON(dir, ".flags.json")
	if errors.Is(err, fs.ErrNotExist) {
		return M{}, nil
	}
	items, ok := doc["items"].(M)
	if err != nil || !ok || num(doc, "version") != 1 || doc["unreadable"] == true {
		return nil, errors.New("媒体标记文件不可读，已保留原文件")
	}
	for _, value := range items {
		entry, ok := value.(M)
		if !ok {
			return nil, errors.New("媒体标记损坏，已保留原文件")
		}
		for k, v := range entry {
			switch k {
			case "archived":
				if _, ok := v.(bool); !ok {
					return nil, errors.New("归档标记损坏，已保留原文件")
				}
			case "pinned_at", "order_at":
				if _, ok := v.(float64); !ok {
					return nil, errors.New("排序标记损坏，已保留原文件")
				}
			}
		}
	}
	return items, nil
}

func writeMediaFlags(root *os.Root, flags M) error {
	return writeMediaJSON(root, ".flags.json", M{"version": 1, "items": flags})
}

func mediaFloat(m M, key string, fallback float64) float64 {
	switch x := m[key].(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	}
	return fallback
}

func applyMediaFlags(m M, flag M) {
	_, m["pinned"] = flag["pinned_at"].(float64)
	m["archived"] = flag["archived"] == true
	m["order_at"] = mediaFloat(flag, "order_at", mediaFloat(m, "order_at", 0))
}

func requireMediaMeta(kind string, m M) bool {
	var keys string
	switch kind {
	case "image":
		keys = "prompt width height steps guidance seed created_at"
	case "video":
		keys = "prompt width height steps guidance seed created_at num_frames duration_s fps"
	case "audio":
		keys = "prompt model audio_type sample_rate duration_s created_at"
	case "voice":
		keys = "name duration_s sample_rate created_at"
	case "input":
		keys = "name duration_s sample_rate channels sha256 created_at"
	case "transcript":
		keys = "id title text model created_at"
	default:
		return false
	}
	for _, k := range strings.Fields(keys) {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

// File ownership requires the expected metadata and a regular file. A
// standalone WAV, MP4 or PNG dropped in a gallery is never deletable via API.
func readMediaRecord(dir *os.Root, kind, id string, flags M) (M, error) {
	if !mediaID.MatchString(id) || kind == "transcript" && !transcriptID.MatchString(id) {
		return nil, errMediaMissing
	}
	a := mediaAreas[kind]
	f, err := openMediaFile(dir, id+a.ext, a.limit)
	if err != nil {
		return nil, errMediaMissing
	}
	defer f.Close()
	var meta M
	if kind == "image" {
		meta, err = readPNGMedia(f)
	} else {
		meta, err = mediaJSON(dir, id+".json")
	}
	if err != nil || !requireMediaMeta(kind, meta) || kind == "transcript" && str(meta, "id") != id {
		return nil, errMediaMissing
	}
	if info, e := f.Stat(); e == nil {
		meta["order_at"] = float64(info.ModTime().UnixNano()) / 1e9
	}
	meta["id"] = id
	applyMediaFlags(meta, obj(flags[id]))
	return meta, nil
}

func (s *Service) mediaRecord(kind, id string) (M, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	dir, err := s.mediaRoot(kind, false)
	if err != nil {
		return nil, errMediaMissing
	}
	defer dir.Close()
	flags, err := mediaFlags(dir)
	if err != nil {
		return nil, err
	}
	return readMediaRecord(dir, kind, id, flags)
}

func (s *Service) openMedia(kind, id string) (*os.File, M, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	dir, err := s.mediaRoot(kind, false)
	if err != nil {
		return nil, nil, errMediaMissing
	}
	defer dir.Close()
	m, err := readMediaRecord(dir, kind, id, nil)
	if err != nil {
		return nil, nil, err
	}
	a := mediaAreas[kind]
	f, err := openMediaFile(dir, id+a.ext, a.limit)
	return f, m, err
}

func (s *Service) saveMedia(ctx context.Context, kind string, meta M, src io.Reader) (M, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	return s.saveMediaLocked(ctx, kind, meta, src)
}
func (s *Service) saveMediaLocked(ctx context.Context, kind string, meta M, src io.Reader) (M, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !s.owner() {
		return nil, noAccess
	}
	dir, err := s.mediaRoot(kind, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	id := randomID()[:32]
	meta = maps.Clone(meta)
	meta["id"], meta["created_at"] = id, time.Now().UTC().Format(time.RFC3339Nano)
	if kind == "transcript" {
		meta["archived"] = false
	}
	if !requireMediaMeta(kind, meta) {
		return nil, errMediaMissing
	}
	if kind == "image" {
		src, err = pngMediaSource(src, meta)
		if err != nil {
			return nil, err
		}
	}
	a := mediaAreas[kind]
	if kind != "transcript" {
		if err = mediaAtomic(dir, id+a.ext, src, a.limit); err != nil {
			return nil, err
		}
	}
	if kind != "image" {
		if err = writeMediaJSON(dir, id+".json", meta); err != nil {
			if kind != "transcript" {
				dir.Remove(id + a.ext)
			}
			return nil, err
		}
	}
	if ctx.Err() != nil || !s.owner() {
		dir.Remove(id + a.ext)
		if kind != "image" && kind != "transcript" {
			dir.Remove(id + ".json")
		}
		return nil, context.Canceled
	}
	meta["archived"], meta["pinned"] = false, false
	return meta, nil
}

func (s *Service) deleteMedia(kind, id string) error {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	return s.deleteMediaLocked(kind, id)
}
func (s *Service) deleteMediaLocked(kind, id string) error {
	dir, err := s.mediaRoot(kind, false)
	if err != nil {
		return errMediaMissing
	}
	defer dir.Close()
	if _, err = readMediaRecord(dir, kind, id, nil); err != nil {
		return err
	}
	flags, err := mediaFlags(dir)
	if err != nil {
		return err
	}
	// Older converted uploads kept a private source alongside the rendered
	// clip. Never follow source_clip_id, which can refer to another asset.
	var source string
	if kind == "audio" {
		name := id + ".source.wav"
		if st, e := dir.Lstat(name); e == nil && st.Mode().IsRegular() {
			source = name
		} else if e != nil && !errors.Is(e, fs.ErrNotExist) {
			return e
		}
	}
	if _, ok := flags[id]; ok {
		delete(flags, id)
		if err = writeMediaFlags(dir, flags); err != nil {
			return err
		}
	}
	if err = dir.Remove(id + mediaAreas[kind].ext); err != nil {
		return err
	}
	if source != "" {
		return errors.Join(dir.Remove(source), dir.Remove(id+".json"))
	}
	if kind != "image" && kind != "transcript" {
		return dir.Remove(id + ".json")
	}
	return nil
}

func (s *Service) updateMedia(kind, id string, patch M) (M, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	dir, err := s.mediaRoot(kind, false)
	if err != nil {
		return nil, errMediaMissing
	}
	defer dir.Close()
	flags, err := mediaFlags(dir)
	if err != nil {
		return nil, err
	}
	meta, err := readMediaRecord(dir, kind, id, flags)
	if err != nil {
		return nil, err
	}
	if kind == "voice" || kind == "transcript" && patch["speaker_names"] != nil {
		if kind == "voice" {
			err = voiceFields(meta, patch)
		} else {
			err = speakerFields(meta, patch)
		}
		if err != nil {
			return nil, err
		}
		for _, k := range []string{"order_at", "pinned", "archived"} {
			delete(meta, k)
		}
		if kind == "transcript" {
			meta["archived"] = false
		}
		if err = writeMediaJSON(dir, id+".json", meta); err != nil {
			return nil, err
		}
		applyMediaFlags(meta, obj(flags[id]))
		return meta, nil
	}
	entry := obj(flags[id])
	for _, k := range []string{"pinned", "archived"} {
		if value, ok := patch[k]; ok {
			b, valid := value.(bool)
			if !valid {
				return nil, fmt.Errorf("%s 应为布尔值", k)
			}
			if k == "archived" {
				entry[k] = b
			} else if b {
				entry["pinned_at"] = float64(time.Now().UnixNano()) / 1e9
			} else {
				delete(entry, "pinned_at")
			}
		}
	}
	flags[id] = entry
	if err = writeMediaFlags(dir, flags); err != nil {
		return nil, err
	}
	applyMediaFlags(meta, entry)
	return meta, nil
}

func (s *Service) listMedia(kind string, archived bool, limit, offset int, before string) ([]M, bool, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	dir, err := s.mediaRoot(kind, false)
	if errors.Is(err, fs.ErrNotExist) {
		return []M{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer dir.Close()
	flags, err := mediaFlags(dir)
	if err != nil {
		return nil, false, err
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, false, err
	}
	type item struct {
		id, cursor string
		pin, order float64
	}
	items := []item{}
	ext := mediaAreas[kind].ext
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ext)
		if !ok || !mediaID.MatchString(id) || !e.Type().IsRegular() {
			continue
		}
		flag := obj(flags[id])
		if (flag["archived"] == true) != archived {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		order := mediaFloat(flag, "order_at", float64(info.ModTime().UnixNano())/1e9)
		row := item{id: id, pin: mediaFloat(flag, "pinned_at", 0), order: order}
		if kind == "transcript" {
			// Speaker edits change file mtime. Use the immutable creation
			// instant and id so the next page survives edits and deletions.
			doc, e := readMediaRecord(dir, kind, id, flags)
			if e != nil {
				continue
			}
			row.cursor = str(doc, "created_at") + "|" + id
			if before != "" && row.cursor >= before {
				continue
			}
		}
		items = append(items, row)
	}
	slices.SortStableFunc(items, func(a, b item) int {
		if kind == "transcript" {
			return strings.Compare(b.cursor, a.cursor)
		}
		if a.pin > b.pin || a.pin == b.pin && a.order > b.order {
			return -1
		}
		if a.pin < b.pin || a.pin == b.pin && a.order < b.order {
			return 1
		}
		return strings.Compare(b.id, a.id)
	})
	out := []M{}
	for _, item := range items {
		if before != "" && kind != "transcript" {
			if item.id == before {
				before = ""
			}
			continue
		}
		m, err := readMediaRecord(dir, kind, item.id, flags)
		if err != nil || kind == "audio" && m["role"] == "source" {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		if len(out) == limit {
			return out, true, nil
		}
		if kind == "transcript" {
			delete(m, "segments")
			delete(m, "words")
		}
		out = append(out, m)
	}
	return out, false, nil
}

func voiceFields(meta, patch M) error {
	for key, maximum := range map[string]int{"name": 80, "language": 64, "transcript": 4000} {
		if v, ok := patch[key]; ok {
			value, ok := v.(string)
			if !ok || len([]rune(value)) > maximum {
				return errors.New("音色信息无效或过长")
			}
			meta[key] = strings.TrimSpace(value)
		}
	}
	if str(meta, "name") == "" {
		return errors.New("请填写音色名称")
	}
	return nil
}

func speakerFields(meta, patch M) error {
	names, ok := patch["speaker_names"].(M)
	if !ok {
		return errors.New("无效的说话人名称")
	}
	known := map[string]bool{}
	for _, speaker := range list(meta["speakers"]) {
		known[str(obj(speaker), "id")] = true
	}
	for id, item := range names {
		name, ok := item.(string)
		if !known[id] || !ok || len([]rune(name)) > 40 {
			return errors.New("说话人不存在或名称过长")
		}
	}
	meta["speaker_names"] = names
	return nil
}
