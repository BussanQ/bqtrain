package native

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
	_ "time/tzdata"
)

// Calendar arithmetic uses civil dates. A skipped clock moves forward by the gap;
// a repeated clock runs only at its first occurrence, matching Studio fold=0.
type schedule struct {
	Kind    string   `json:"kind"`
	At      string   `json:"at,omitempty"`
	Time    string   `json:"time,omitempty"`
	Hours   int      `json:"hours,omitempty"`
	Days    []int    `json:"days,omitempty"`
	Between []string `json:"between,omitempty"`
	Every   int      `json:"every,omitempty"`
	Day     int      `json:"day,omitempty"`
	Start   string   `json:"start,omitempty"`
	Until   string   `json:"until,omitempty"`
}

const dayLayout = "2006-01-02"

func clockMinute(v string) int {
	t, e := time.Parse("15:04", v)
	if e != nil || len(v) != 5 {
		return -1
	}
	return t.Hour()*60 + t.Minute()
}
func civil(day time.Time, minute int, zone *time.Location) time.Time {
	wall := day.Add(time.Duration(minute) * time.Minute)
	_, early := wall.Add(-36 * time.Hour).In(zone).Zone()
	first := wall.Add(-time.Duration(early) * time.Second)
	_, actual := first.In(zone).Zone()
	// A candidate maps back to the requested wall time exactly when its
	// actual UTC offset matches the one we subtracted. Try the pre-change
	// offset first so a repeated wall time selects its first occurrence.
	if actual == early {
		return first
	}
	adjusted := wall.Add(-time.Duration(actual) * time.Second)
	_, offset := adjusted.In(zone).Zone()
	if offset == actual {
		return adjusted
	}
	// Neither candidate round-trips: the requested clock was skipped.
	return first
}
func (p schedule) match(d time.Time) bool {
	switch p.Kind {
	case "weekly", "hourly":
		return len(p.Days) == 0 || slices.Contains(p.Days, (int(d.Weekday())+6)%7+1)
	case "monthly":
		return d.Day() == p.Day || d.Day() < p.Day && d.AddDate(0, 0, 1).Day() == 1
	}
	return true
}
func (p schedule) unit(d time.Time) int {
	switch p.Kind {
	case "weekly":
		return (int(d.Unix()/86400) + 719162) / 7
	case "monthly":
		return d.Year()*12 + int(d.Month())
	}
	return int(d.Unix() / 86400)
}
func nextTime(task M, after, anchor int64) (any, error) {
	var p schedule
	bad := errors.New("计划时间、频率或时区无效")
	name := str(task, "timezone")
	zone, e := time.LoadLocation(name)
	if e != nil || name == "" || name == "Local" || len(name) > 64 || json.Unmarshal([]byte(encode(task["schedule"])), &p) != nil {
		return nil, bad
	}
	raw := obj(task["schedule"])
	allowed := []string{"kind"}
	switch p.Kind {
	case "once":
		allowed = append(allowed, "at")
	case "hourly":
		allowed = append(allowed, "hours", "days", "between", "until")
	case "daily", "weekly", "monthly":
		allowed = append(allowed, "time", "start", "every", "until")
		if p.Kind == "weekly" {
			allowed = append(allowed, "days")
		}
		if p.Kind == "monthly" {
			allowed = append(allowed, "day")
		}
	default:
		return nil, bad
	}
	for k := range raw {
		if !slices.Contains(allowed, k) {
			return nil, bad
		}
	}
	if p.Kind == "once" {
		d, err := time.Parse("2006-01-02T15:04", p.At)
		if err != nil || len(p.At) != 16 {
			return nil, bad
		}
		v := civil(d.Truncate(24*time.Hour), d.Hour()*60+d.Minute(), zone).UnixMilli()
		if v > after {
			return v, nil
		}
		return nil, nil
	}
	if p.Until != "" {
		if _, e := time.Parse(dayLayout, p.Until); e != nil {
			return nil, bad
		}
	}
	for i, d := range p.Days {
		if d < 1 || d > 7 || slices.Contains(p.Days[:i], d) {
			return nil, bad
		}
	}
	if (p.Kind == "weekly" || p.Days != nil) && len(p.Days) == 0 {
		return nil, bad
	}
	valid := func(v int64) (any, error) {
		if p.Until != "" && time.UnixMilli(v).In(zone).Format(dayLayout) > p.Until {
			return nil, nil
		}
		return v, nil
	}
	today, _ := time.Parse(dayLayout, time.UnixMilli(after).In(zone).Format(dayLayout))
	every := 1
	start := today
	first, last, step := clockMinute(p.Time), clockMinute(p.Time), 1440
	if p.Kind == "hourly" {
		if p.Hours < 1 || p.Hours > 24 {
			return nil, bad
		}
		if p.Between == nil && len(p.Days) == 0 {
			interval := int64(p.Hours) * 3600000
			if anchor == 0 {
				return valid(after + interval)
			}
			return valid(anchor + ((after-anchor)/interval+1)*interval)
		}
		first, last, step = 0, 1439, p.Hours*60
		if p.Between != nil {
			if len(p.Between) != 2 {
				return nil, bad
			}
			first, last = clockMinute(p.Between[0]), clockMinute(p.Between[1])
			if first < 0 || first >= last {
				return nil, bad
			}
		}
	} else {
		if first < 0 || p.Kind == "monthly" && (p.Day < 1 || p.Day > 31) {
			return nil, bad
		}
		if _, ok := raw["every"]; ok {
			every = p.Every
		}
		if every < 1 || every > 99 || (every > 1) != (p.Start != "") {
			return nil, bad
		}
		if every > 1 {
			start, e = time.Parse(dayLayout, p.Start)
			if e != nil || p.Until != "" && p.Start > p.Until {
				return nil, bad
			}
		}
	}
	for !p.match(start) {
		start = start.AddDate(0, 0, 1)
	}
	if today.Before(start) {
		today = start
	}
	for i := 0; i < 31*(every+1); i++ {
		d := today.AddDate(0, 0, i)
		if !p.match(d) || (p.unit(d)-p.unit(start))%every != 0 {
			continue
		}
		for m := first; m <= last; m += step {
			if v := civil(d, m, zone).UnixMilli(); v > after {
				return valid(v)
			}
		}
	}
	return nil, nil
}
