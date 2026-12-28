package native

import (
	"context"
	"errors"
	"maps"
	"net/http"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

const updateBundle = "runtime-updates"

var updateOrder = []string{"llama.cpp", "audio.cpp", "whisper.cpp"}
var updateIDs = map[string]string{"audio.cpp": engines.Audio, "whisper.cpp": engines.Whisper}
var staleRelease = errors.New("引擎版本已改变，请刷新后确认")

func updateGroup(name string) string {
	if name == "llama.cpp" {
		return "llama"
	}
	return "audio"
}

// The browser only selects component/version pairs from the most recent
// report. Never accept a package URL, path or digest from a request.
func (s *Service) manageUpdates(action string, data, m M) (any, error) {
	selected := obj(m["versions"])
	if len(selected) < 1 || len(selected) > len(updateOrder) {
		return nil, noAccess
	}
	skipped := obj(data["skipped"])
	details := M{}
	for name, v := range selected {
		if name != "llama.cpp" && updateIDs[name] == "" {
			return nil, noAccess
		}
		tag, ok := v.(string)
		if !ok || tag == "" {
			return nil, noAccess
		}
		if action == "undo" {
			if skipped[name] != tag && s.reminders.hidden[name] != tag {
				return nil, staleRelease
			}
			continue
		}
		key := updateGroup(name)
		if obj(data[key+"_updates"])[name] != tag {
			return nil, staleRelease
		}
		details[name] = obj(obj(data[key+"_details"])[name])
	}
	switch action {
	case "hide":
		maps.Copy(s.reminders.hidden, selected)
	case "skip":
		maps.Copy(skipped, selected)
		data["skipped"] = skipped
		if e := s.set(reminderKey, data); e != nil {
			return nil, e
		}
	case "undo":
		for name, tag := range selected {
			if skipped[name] == tag {
				delete(skipped, name)
			}
		}
		data["skipped"] = skipped
		if e := s.set(reminderKey, data); e != nil {
			return nil, e
		}
		for name, tag := range selected {
			if s.reminders.hidden[name] == tag {
				delete(s.reminders.hidden, name)
			}
		}
	case "apply":
		if m["confirmed"] != true {
			return nil, noAccess
		}
		return s.runManaged(updateBundle, "update", func(ctx context.Context, log engines.Progress) error {
			for _, name := range updateOrder {
				tag := str(selected, name)
				if tag == "" {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if !s.owner() {
					return noAccess
				}
				emit := func(phase string, done, total int64, line string) { log(name+" · "+phase, done, total, line) }
				emit("prepare", 0, 0, name+" "+tag)
				if err := s.installReported(ctx, name, tag, obj(details[name]), emit); err != nil {
					return err
				}
				s.forgetUpdate(name, tag)
				emit("ready", 1, 1, name+" ✓")
			}
			return nil
		})
	default:
		return nil, noAccess
	}
	return s.reminderReport(data), nil
}

func (s *Service) installReported(ctx context.Context, name, tag string, detail M, log engines.Progress) error {
	if str(detail, "latest_tag") != tag || str(detail, "installed_tag") == "" {
		return staleRelease
	}
	if id := updateIDs[name]; id != "" {
		store := s.engineStore()
		state := store.Status(id)
		if state.Current == nil || state.Current.Dir != detail["generation"] ||
			state.Current.Version != detail["installed_tag"] ||
			state.Version != tag ||
			state.Profile != detail["backend"] ||
			engineNotice(state)["update_available"] != true {
			return staleRelease
		}
		return store.Apply(ctx, id, "update", log)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "/api/llama/update-status?local_only=true", nil)
	value, e := s.engine(req, "llama/update-status", nil)
	if e != nil {
		return e
	}
	v := obj(value)
	if v["supported"] != true || v["installed_tag"] != detail["installed_tag"] || v["latest_tag"] != tag ||
		v["to_backend"] != detail["backend"] ||
		(v["update_available"] != true && v["backend_migration_available"] != true) {
		return staleRelease
	}
	s.engineMu.Lock()
	release := s.latest
	s.engineMu.Unlock()
	if release.Tag != tag || hostenv.LlamaOfficial != detail["source"] {
		return staleRelease
	}
	if id := str(detail, "backend"); id != "" {
		b, ok := hostenv.ChooseLlamaBuild(release.Builds(), id, s.training.device)
		if !ok {
			return staleRelease
		}
		release = release.WithBuild(b)
	}
	if release.Asset.URL == "" || release.Size() != int64(num(detail, "size")) {
		return staleRelease
	}
	done := make(chan error, 1)
	if _, err := s.runLlamaUpdate(ctx, release, "", "", func(n, total int64) { log("download", n, total, "") }, done); err != nil {
		return err
	}
	return <-done
}

// Keep successful components removed even when a later component fails or the
// user cancels the remaining work. Never erase a newer check's result.
func (s *Service) forgetUpdate(name, tag string) {
	st := &s.reminders
	st.Lock()
	defer st.Unlock()
	data := obj(s.get(reminderKey, nil))
	key := updateGroup(name)
	if obj(data[key+"_updates"])[name] != tag {
		return
	}
	delete(obj(data[key+"_updates"]), name)
	delete(obj(data[key+"_details"]), name)
	if obj(data["skipped"])[name] == tag {
		delete(obj(data["skipped"]), name)
	}
	delete(st.hidden, name)
	if e := s.set(reminderKey, data); e != nil {
		s.log(hostenv.SafeLine(e.Error()))
	}
}
