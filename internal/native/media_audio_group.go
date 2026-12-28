package native

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
)

func (s *Service) saveAudioTracks(ctx context.Context, m M, tracks []audioTrack) (M, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	clips := []M{}
	saved := false
	defer func() {
		if !saved {
			for _, clip := range clips {
				s.deleteMediaLocked("audio", str(clip, "id"))
			}
		}
	}()
	group := randomID()[:32]
	settings := M{}
	for _, key := range []string{"instructions", "speed", "voice", "language", "max_tokens", "options", "duration_s", "variations", "mode", "lyrics", "instrumental", "edit", "convert"} {
		if v := m[key]; v != nil {
			settings[key] = v
		}
	}
	source := M{}
	if flow := str(m, "workflow"); flow == "convert" || flow == "separate" || flow == "edit" ||
		flow == "music" && m["mode"] == "edit" {
		src := obj(obj(m["inputs"])["source"])
		for _, k := range []string{"clip_id", "input_id", "voice_id"} {
			if id := str(src, k); mediaID.MatchString(id) {
				source[k] = id
			}
		}
	}
	for i, track := range tracks {
		meta := track.sound.meta()
		meta["prompt"], meta["model"], meta["workflow"], meta["audio_type"] = str(
			m,
			"text",
		), str(
			m,
			"model",
		), str(
			m,
			"workflow",
		), str(
			m,
			"workflow",
		)
		meta["settings"], meta["seed"], meta["role"] = settings, m["seed"], track.role
		if m["seed"] != nil && m["workflow"] == "music" && len(tracks) == num(m, "variations") {
			meta["seed"] = num(m, "seed") + i
		}
		meta["group_id"], meta["group_index"], meta["group_count"] = group, i+1, len(tracks)
		if len(source) == 1 {
			meta["source"] = source
		}
		rec, err := s.saveMediaLocked(ctx, "audio", meta, bytes.NewReader(track.sound.bytes()))
		if err != nil {
			return nil, err
		}
		clips = append(clips, rec)
	}
	saved = true
	return M{"model": m["model"], "group_id": group, "clips": clips}, nil
}

func (s *Service) audioSource(w http.ResponseWriter, r *http.Request, id string) (any, error) {
	meta, err := s.mediaRecord("audio", id)
	if err != nil {
		return nil, err
	}
	root, err := s.mediaRoot("audio", false)
	if err != nil {
		return nil, errMediaMissing
	}
	defer root.Close()
	if f, e := openMediaFile(root, id+".source.wav", mediaSoundMax); e == nil {
		defer f.Close()
		return serveMedia(w, r, id+"-source.wav", "audio/wav", f)
	}
	// New groups retain a link, not a second copy of private recordings.
	// Removing the input also removes access through this endpoint.
	ref := obj(meta["source"])
	if len(ref) != 1 {
		return nil, errMediaMissing
	}
	for key, kind := range map[string]string{"voice_id": "voice", "clip_id": "audio", "input_id": "input"} {
		src := str(ref, key)
		if !mediaID.MatchString(src) || kind == "audio" && src == id {
			continue
		}
		f, _, e := s.openMedia(kind, src)
		if e != nil {
			return nil, errMediaMissing
		}
		defer f.Close()
		return serveMedia(w, r, id+"-source.wav", "audio/wav", f)
	}
	return nil, errMediaMissing
}

func (s *Service) audioGroup(w http.ResponseWriter, r *http.Request, path string) (any, error) {
	id, action, _ := strings.Cut(path, "/")
	if !mediaID.MatchString(id) || action != "" && action != "file" {
		return nil, errMediaRoute
	}
	if r.Method == "DELETE" {
		if action != "" || r.URL.Query().Get("confirmed") != "true" {
			return nil, errors.New("请先确认删除整组音轨")
		}
		s.workspace.library.Lock()
		defer s.workspace.library.Unlock()
	} else if r.Method != "GET" {
		return nil, errMediaRoute
	}
	s.media.files.Lock()
	locked := true
	defer func() {
		if locked {
			s.media.files.Unlock()
		}
	}()
	if !s.owner() {
		return nil, noAccess
	}
	dir, err := s.mediaRoot("audio", false)
	if err != nil {
		return nil, errMediaMissing
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, err
	}
	flags, err := mediaFlags(dir)
	if err != nil {
		return nil, err
	}
	var clips []M
	for _, item := range entries {
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		clip, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok || !mediaID.MatchString(clip) || !item.Type().IsRegular() {
			continue
		}
		meta, e := mediaJSON(dir, item.Name())
		if e != nil || str(meta, "group_id") != id {
			continue
		}
		rec, e := readMediaRecord(dir, "audio", clip, flags)
		if e != nil || str(rec, "group_id") != id {
			return nil, errMediaMissing
		}
		clips = append(clips, rec)
		if len(clips) > 64 {
			return nil, errMediaSize
		}
	}
	if len(clips) == 0 {
		return nil, errMediaMissing
	}
	slices.SortFunc(clips, func(a, b M) int {
		if num(a, "group_index") != num(b, "group_index") {
			return num(a, "group_index") - num(b, "group_index")
		}
		return strings.Compare(str(a, "id"), str(b, "id"))
	})
	if r.Method == "DELETE" {
		if expected := r.URL.Query().Get("count"); expected != "" && expected != fmt.Sprint(len(clips)) {
			return nil, errors.New("组内音轨已变更，请重新确认")
		}
		if err = s.deleteTracks(r.Context(), dir, flags, clips); err != nil {
			return nil, err
		}
		return M{"deleted": len(clips)}, nil
	}
	if action == "" {
		return M{"clips": clips, "group_id": id}, nil
	}
	// Obtain stable file handles as a unit, and release the workspace lock
	// before writing to the browser so a slow download cannot stall chat.
	files := []*os.File{}
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	for _, clip := range clips {
		f, e := openMediaFile(dir, str(clip, "id")+".wav", mediaSoundMax)
		if e != nil {
			return nil, e
		}
		files = append(files, f)
	}
	s.media.files.Unlock()
	locked = false
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="tracks-`+id+`.zip"`)
	w.Header().Set("Cache-Control", "private, no-store")
	z := zip.NewWriter(w)
	for i, f := range files {
		role := str(clips[i], "role")
		if !mediaID.MatchString(role) {
			role = "track"
		}
		dest, e := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%02d-%s.wav", i+1, role), Method: zip.Store})
		if e != nil {
			return nil, sent
		}
		if _, e = io.Copy(dest, f); e != nil {
			return nil, sent
		}
	}
	z.Close()
	return nil, sent
}

// Stage the audio/metadata pairs in the same directory, rolling back renames
// and flags if a later file or the resource-library transaction fails.
func (s *Service) deleteTracks(ctx context.Context, dir *os.Root, flags M, clips []M) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	committed, changed := false, false
	next := maps.Clone(flags)
	staged := map[string]string{}
	defer func() {
		for name, temp := range staged {
			if committed {
				dir.Remove(temp)
			} else {
				dir.Rename(temp, name)
			}
		}
		if !committed && changed {
			writeMediaFlags(dir, flags)
		}
	}()
	for _, clip := range clips {
		id := str(clip, "id")
		for _, suffix := range []string{".json", ".wav", ".source.wav"} {
			name := id + suffix
			st, e := dir.Lstat(name)
			if suffix == ".source.wav" && errors.Is(e, fs.ErrNotExist) {
				continue
			}
			if e != nil || !st.Mode().IsRegular() {
				return errMediaMissing
			}
			temp := ".track-" + randomID() + ".deleting"
			if e = dir.Rename(name, temp); e != nil {
				return e
			}
			staged[name] = temp
		}
		delete(next, id)
		if _, e := tx.ExecContext(ctx, "DELETE FROM library_entries WHERE item_id=?", "audio:"+id); e != nil {
			return e
		}
	}
	if len(next) != len(flags) {
		if err = writeMediaFlags(dir, next); err != nil {
			return err
		}
		changed = true
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}
