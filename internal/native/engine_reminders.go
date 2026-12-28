package native

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

const reminderKey = "bq_engine_reminders"

type reminderState struct {
	sync.Mutex
	checked map[string]time.Time
	hidden  M
}

func engineNotice(status engines.Status) M {
	out := M{
		"latest_tag": status.Version,
		"size":       status.Size,
		"backend":    status.Profile,
		"source":     status.ID,
		"supported":  !status.Custom && status.Reason == "",
	}
	if status.Current != nil && !status.Custom {
		out["installed_tag"] = status.Current.Version
		out["generation"] = status.Current.Dir
		out["update_available"] = status.Ready && status.Current.Version != status.Version
	}
	return out
}
func (s *Service) speechReleases() (M, M) {
	store := s.engineStore()
	return engineNotice(store.Status(engines.Audio)), engineNotice(store.Status(engines.Whisper))
}

var reminderIntervals = map[string]time.Duration{
	"always":   0,
	"daily":    24 * time.Hour,
	"weekly":   7 * 24 * time.Hour,
	"biweekly": 14 * 24 * time.Hour,
	"monthly":  30 * 24 * time.Hour,
}

func reminderDue(freq string, last int, session, now time.Time) bool {
	period, enabled := reminderIntervals[freq]
	if !enabled {
		return false
	}
	// "always" means once per service session, including a reconnect.
	if freq == "always" {
		return session.IsZero()
	}
	t := time.UnixMilli(int64(last))
	return last <= 0 || now.Before(t) || now.Sub(t) >= period
}
func (s *Service) engineReminders(r *http.Request, m M) (any, error) {
	if s.member != nil || !s.owner() || location(r.Context()).Remote {
		return nil, noAccess
	}
	st := &s.reminders
	st.Lock()
	defer st.Unlock()
	if st.hidden == nil {
		st.hidden = M{}
	}
	if st.checked == nil {
		st.checked = map[string]time.Time{}
	}
	data := obj(s.get(reminderKey, nil))
	for _, id := range []string{"llama", "audio"} {
		if str(data, id) == "" {
			data[id] = "off"
		}
	}
	switch r.Method {
	case "GET":
	case "PUT":
		for _, id := range []string{"llama", "audio"} {
			freq, ok := m[id].(string)
			if _, known := reminderIntervals[freq]; !ok || !known && freq != "off" {
				return nil, errors.New("请选择更新提醒频率")
			}
			if data[id] != freq {
				delete(st.checked, id)
				delete(data, id+"_checked")
				delete(data, id+"_updates")
				delete(data, id+"_details")
			}
			data[id] = freq
		}
		if err := s.set(reminderKey, data); err != nil {
			return nil, err
		}
	case "POST":
		action := str(m, "action")
		if slices.Contains([]string{"skip", "undo", "hide", "apply"}, action) {
			return s.manageUpdates(action, data, m)
		}
		if !slices.Contains([]string{"due", "check"}, action) {
			return nil, noAccess
		}
		force := action == "check"
		at := time.Now()
		pending := M{}
		dirty := false
		for _, id := range []string{"audio", "llama"} {
			if !force && !reminderDue(str(data, id), num(data, id+"_checked"), st.checked[id], at) {
				continue
			}
			// Do not repeatedly hit the network after an offline startup.
			if !force && !st.checked[id].IsZero() && at.Sub(st.checked[id]) < time.Hour {
				continue
			}
			st.checked[id] = at
			updates := M{}
			details := M{}
			if id == "llama" {
				if dir, src := s.engineDir(); dir != "" && src != "selected" {
					ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
					req, _ := http.NewRequestWithContext(ctx, "GET", "/api/llama/update-status?force_refresh=true", nil)
					v, e := s.engine(req, "llama/update-status", nil)
					cancel()
					if e != nil {
						if force {
							data["check_error"] = true
						}
						continue
					}
					report := obj(v)
					if (report["update_available"] == true || report["backend_migration_available"] == true) &&
						str(report, "installed_tag") != "" {
						updates["llama.cpp"] = report["latest_tag"]
						s.engineMu.Lock()
						release := s.latest
						s.engineMu.Unlock()
						details["llama.cpp"] = M{
							"installed_tag": report["installed_tag"],
							"latest_tag":    report["latest_tag"],
							"source":        hostenv.LlamaOfficial,
							"size":          report["update_size_bytes"],
							"backend":       report["to_backend"],
							"from":          report["from_backend"],
							"notes":         release.Notes,
							"url":           release.URL,
						}
					}
				}
			} else {
				audio, whisper := s.speechReleases()
				if audio["update_available"] == true {
					updates["audio.cpp"] = audio["latest_tag"]
					details["audio.cpp"] = audio
				}
				if whisper["update_available"] == true {
					updates["whisper.cpp"] = whisper["latest_tag"]
					details["whisper.cpp"] = whisper
				}
			}
			data[id+"_updates"] = updates
			data[id+"_details"] = details
			data[id+"_checked"] = at.UnixMilli()
			dirty = true
			for name, tag := range updates {
				if obj(data["skipped"])[name] != tag && st.hidden[name] != tag {
					pending[name] = tag
				}
			}
		}
		checkFailed := data["check_error"] == true
		delete(data, "check_error")
		if dirty && s.owner() {
			if e := s.set(reminderKey, data); e != nil {
				return nil, e
			}
		}
		data["check_error"] = checkFailed
		data["pending"] = pending
	default:
		return nil, pass
	}
	return s.reminderReport(data), nil
}

func (s *Service) reminderReport(data M) M {
	result := maps.Clone(data)
	result["hidden"] = maps.Clone(s.reminders.hidden)
	h := &s.managed
	h.Lock()
	if h.job.Engine == updateBundle {
		job := h.job
		job.Log = slices.Clone(job.Log)
		result["job"] = job
	}
	h.Unlock()
	return result
}
