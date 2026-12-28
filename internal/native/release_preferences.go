package native

import (
	"encoding/json"
	"errors"
)

type ReleasePreferences struct {
	Interval string `json:"interval"`
	Checked  int64  `json:"checked"`
	Ignored  string `json:"ignored"`
	Later    int64  `json:"later"`
}

func releaseKey(desktop bool) string {
	if desktop {
		return "desktop_release_preferences"
	}
	return "service_release_preferences"
}
func (s *Service) ReleasePreferences(desktop bool) ReleasePreferences {
	p := ReleasePreferences{Interval: "off"}
	_ = json.Unmarshal([]byte(encode(s.get(releaseKey(desktop), M{}))), &p)
	return p
}
func (s *Service) SaveReleasePreferences(desktop bool, p ReleasePreferences) error {
	if !s.owner() || s.member != nil {
		return noAccess
	}
	if p.Interval != "off" && p.Interval != "daily" && p.Interval != "weekly" {
		return errors.New("请选择有效的应用更新检查频率")
	}
	return s.set(releaseKey(desktop), p)
}
