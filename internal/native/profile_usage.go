package native

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"bqtrain/internal/transfer"
)

func usageModelName(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "未知模型"
	}
	if filepath.IsAbs(name) || strings.Contains(name, `\`) {
		name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	}
	return transfer.Short(name, 256)
}
func cachedCount(u M) int {
	return max(
		tokenCount(obj(u["prompt_tokens_details"]), "cached_tokens"),
		tokenCount(obj(u["input_tokens_details"]), "cached_tokens"),
		tokenCount(u, "cache_read_input_tokens"),
		tokenCount(u, "cached_tokens"),
	)
}

// Keep aggregates only. A 15-minute UTC boundary allows the same data to be
// grouped by local date in time zones such as Asia/Kathmandu. This table
// contains no request IDs, prompts, API keys, responses or headers.
func (s *Service) trackAPI(grant apiGrant, id, path, model string) func(string, M) {
	if !grant.preview && path != countPath {
		s.monitor.lastAPI.Store(now())
	}
	finish := s.trackRequest(id, path, model, true)
	when := time.Now()
	return func(status string, usage M) {
		finish(status, usage)
		if status != "completed" || grant.preview || path == countPath {
			return
		}
		host := s
		if s.member != nil {
			host = s.member.host
		}
		if e := host.addAPIUsage(when, grant.account, model, usage); e != nil && host.ctx.Err() == nil {
			host.log("API 用量汇总未能保存")
		}
	}
}
func (s *Service) addAPIUsage(when time.Time, account, model string, u M) error {
	input := max(tokenCount(u, "prompt_tokens"), tokenCount(u, "input_tokens"))
	output := max(tokenCount(u, "completion_tokens"), tokenCount(u, "output_tokens"))
	_, e := s.db.ExecContext(
		s.ctx,
		`INSERT INTO bq_api_usage(account,bucket,model,calls,input,output,cached)
 SELECT ?,?,?,1,?,?,? WHERE ?='' OR EXISTS(SELECT 1 FROM bq_api_members WHERE id=?)
 ON CONFLICT(account,bucket,model) DO UPDATE SET calls=calls+1,input=input+excluded.input,output=output+excluded.output,cached=cached+excluded.cached`,
		account,
		when.UTC().Truncate(15*time.Minute).Unix(),
		usageModelName(model),
		input,
		output,
		min(cachedCount(u), input),
		account,
		account,
	)
	return e
}

type usageTotals struct {
	Messages    int64 `json:"messages"`
	APIRequests int64 `json:"api_requests"`
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	Cached      int64 `json:"cached"`
	ChatTokens  int64 `json:"chat_tokens"`
	APITokens   int64 `json:"api_tokens"`
	Total       int64 `json:"total"`
}

func (v *usageTotals) add(other usageTotals) {
	v.Messages += other.Messages
	v.APIRequests += other.APIRequests
	v.Input += other.Input
	v.Output += other.Output
	v.Cached += other.Cached
	v.ChatTokens += other.ChatTokens
	v.APITokens += other.APITokens
	v.Total += other.Total
}

type dayUsage struct {
	Date string `json:"date"`
	usageTotals
}
type modelUsage struct {
	Name string `json:"name"`
	usageTotals
}
type trainingStats struct {
	Runs      int      `json:"runs"`
	Completed int      `json:"completed"`
	Steps     int64    `json:"steps"`
	Tokens    int64    `json:"tokens"`
	Seconds   int64    `json:"seconds"`
	BestLoss  *float64 `json:"best_loss"`
	Recent    []M      `json:"recent"`
}
type usageStats struct {
	usageTotals
	Today         string        `json:"today"`
	Days          []*dayUsage   `json:"days"`
	Models        []*modelUsage `json:"models"`
	Chats         int           `json:"chats"`
	LongestChat   int           `json:"longest_chat"`
	Peak          int64         `json:"peak"`
	PeakDay       string        `json:"peak_day"`
	Streak        int           `json:"streak"`
	LongestStreak int           `json:"longest_streak"`
	Tools         int           `json:"tools"`
	Attachments   int           `json:"attachments"`
	Elapsed       float64       `json:"elapsed_ms"`
	AverageSpeed  float64       `json:"average_speed"`
	BestSpeed     float64       `json:"best_speed"`
	First         float64       `json:"first_ms"`
	Training      trainingStats `json:"training"`
}
type usageRollup struct {
	usageStats
	zone     *time.Location
	activity map[string]*dayUsage
	models   map[string]*modelUsage
	rates    int
	firsts   int
}

func (u *usageRollup) entry(at time.Time, model string, v usageTotals) {
	day := at.In(u.zone).Format(time.DateOnly)
	if day > u.Today || day < "1970-01-01" {
		return
	}
	v.Total = v.Input + v.Output
	if v.APIRequests != 0 {
		v.APITokens = v.Total
	} else {
		v.ChatTokens = v.Total
	}
	u.usageTotals.add(v)
	if u.activity[day] == nil {
		u.activity[day] = &dayUsage{Date: day}
	}
	u.activity[day].add(v)
	if model == "" && v.Total == 0 && v.APIRequests == 0 {
		return
	}
	model = usageModelName(model)
	if u.models[model] == nil {
		u.models[model] = &modelUsage{Name: model}
	}
	u.models[model].add(v)
}
func (u *usageRollup) chatMetrics(v M) (usageTotals, string) {
	stats := obj(v["bq"])
	if len(stats) == 0 {
		old := obj(v["contextUsage"])
		timing := obj(v["serverTimings"])
		var legacy chatStats
		legacy.observe(
			M{
				"usage":   M{"prompt_tokens": old["promptTokens"], "completion_tokens": old["completionTokens"]},
				"timings": timing,
			},
			"",
		)
		stats = M{"model": v["modelId"], "elapsed": obj(v["timing"])["totalStreamTime"]}
		legacy.save(stats)
	}
	vIn := max(tokenCount(stats, "input"), tokenCount(stats, "promptTokens"))
	vOut := tokenCount(stats, "tokens")
	elapsed := positiveMetric(stats["elapsed"])
	if elapsed <= 86400000 {
		u.Elapsed += elapsed
	}
	speed := positiveMetric(stats["decodeTps"])
	if speed > 0 && speed < 1e8 && stats["partial"] != true &&
		(stats["decodeMs"] == nil || positiveMetric(stats["decodeMs"]) > 0) {
		u.AverageSpeed += speed
		u.BestSpeed = max(u.BestSpeed, speed)
		u.rates++
	}
	if first := positiveMetric(stats["firstMs"]); first > 0 && first <= 86400000 && (elapsed == 0 || first <= elapsed) {
		u.First += first
		u.firsts++
	}
	return usageTotals{
			Messages: 1,
			Input:    int64(vIn),
			Output:   int64(vOut),
			Cached:   int64(min(vIn, tokenCount(stats, "cached"))),
		}, str(
			stats,
			"model",
		)
}
func (u *usageRollup) readChats(ctx context.Context, db *sql.DB) error {
	// Project only counters and metadata. In particular, don't copy image or
	// audio base64 strings into the analytics response.
	rs, e := db.QueryContext(
		ctx,
		`SELECT m.thread_id,m.role,m.created_at,coalesce(m.metadata_json,'{}'),coalesce(t.model_id,''),
 coalesce(json_array_length(m.attachments_json),0),
 CASE WHEN m.role='assistant' AND instr(m.content_json,'"tool-call"')>0
 THEN (SELECT count(*) FROM json_each(m.content_json) WHERE type='object' AND json_extract(value,'$.type')='tool-call') ELSE 0 END
 FROM chat_messages m JOIN chat_threads t ON t.id=m.thread_id ORDER BY m.thread_id,m.created_at`,
	)
	if e != nil {
		return e
	}
	defer rs.Close()
	var current string
	length := 0
	for rs.Next() {
		var id, role, raw, model string
		var stamp int64
		var attachments, tools int
		if e = rs.Scan(&id, &role, &stamp, &raw, &model, &attachments, &tools); e != nil {
			return e
		}
		if current != id {
			u.Chats++
			current = id
			length = 0
		}
		length++
		u.LongestChat = max(u.LongestChat, length)
		u.Attachments += attachments
		u.Tools += tools
		v := usageTotals{Messages: 1}
		if role == "assistant" {
			var meta M
			_ = json.Unmarshal([]byte(raw), &meta)
			var observed string
			v, observed = u.chatMetrics(meta)
			if observed != "" {
				model = observed
			}
		} else {
			model = ""
		}
		u.entry(time.UnixMilli(stamp), model, v)
	}
	return rs.Err()
}

func (u *usageRollup) readAPI(ctx context.Context, db *sql.DB, account string) error {
	rs, e := db.QueryContext(
		ctx,
		"SELECT bucket,model,calls,input,output,cached FROM bq_api_usage WHERE account=?",
		account,
	)
	if e != nil {
		return e
	}
	defer rs.Close()
	for rs.Next() {
		var stamp int64
		var model string
		var v usageTotals
		if e = rs.Scan(&stamp, &model, &v.APIRequests, &v.Input, &v.Output, &v.Cached); e != nil {
			return e
		}
		u.entry(time.Unix(stamp, 0), model, v)
	}
	return rs.Err()
}
func (u *usageRollup) readTraining(ctx context.Context, db *sql.DB) error {
	rs, e := db.QueryContext(ctx, `SELECT r.id,r.media,r.started,json_extract(r.record,'$.status'),
 coalesce(json_extract(r.record,'$.model_name'),''),coalesce(json_extract(r.record,'$.final_step'),json_extract(r.record,'$.step'),0),
 coalesce(json_extract(r.record,'$.duration_seconds'),json_extract(r.record,'$.ended_at')-r.started,0),
 coalesce((SELECT json_extract(point,'$.num_tokens') FROM bq_train_metrics WHERE id=r.id AND json_extract(point,'$.num_tokens') IS NOT NULL ORDER BY step DESC LIMIT 1),json_extract(r.record,'$.final_num_tokens'),0),
 coalesce((SELECT min(json_extract(point,'$.loss')) FROM bq_train_metrics WHERE id=r.id AND json_type(point,'$.loss') IN ('integer','real')),json_extract(r.record,'$.final_loss'))
 FROM bq_train_runs r ORDER BY r.started DESC,r.id`)
	if e != nil {
		return e
	}
	defer rs.Close()
	runs := &u.Training
	runs.Recent = []M{}
	for rs.Next() {
		var id, model string
		var stamp int64
		var media bool
		var status sql.NullString
		var steps, seconds, tokens, loss any
		if e = rs.Scan(&id, &media, &stamp, &status, &model, &steps, &seconds, &tokens, &loss); e != nil {
			return e
		}
		runs.Runs++
		if status.String == "completed" {
			runs.Completed++
		}
		runs.Tokens += int64(positiveMetric(tokens))
		runs.Steps += int64(positiveMetric(steps))
		runs.Seconds += int64(positiveMetric(seconds))
		var point *float64
		switch loss.(type) {
		case float64, int64:
			value := positiveMetric(loss)
			if f, ok := loss.(float64); ok {
				value = f
			} else if n, ok := loss.(int64); ok {
				value = float64(n)
			}
			if !math.IsNaN(value) && !math.IsInf(value, 0) {
				point = &value
				if runs.BestLoss == nil || value < *runs.BestLoss {
					runs.BestLoss = point
				}
			}
		}
		if len(runs.Recent) < 8 {
			runs.Recent = append(
				runs.Recent,
				M{
					"id":      id,
					"media":   media,
					"model":   usageModelName(model),
					"steps":   steps,
					"loss":    point,
					"started": stamp,
					"status":  status.String,
				},
			)
		}
	}
	return rs.Err()
}

func (u *usageRollup) finish() {
	if u.rates > 0 {
		u.AverageSpeed /= float64(u.rates)
	}
	if u.firsts > 0 {
		u.First /= float64(u.firsts)
	}
	u.Models = []*modelUsage{}
	for _, model := range u.models {
		u.Models = append(u.Models, model)
	}
	slices.SortFunc(u.Models, func(a, b *modelUsage) int {
		if a.Total > b.Total {
			return -1
		}
		if a.Total < b.Total {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	u.Days = []*dayUsage{}
	for _, day := range u.activity {
		u.Days = append(u.Days, day)
	}
	slices.SortFunc(u.Days, func(a, b *dayUsage) int { return strings.Compare(a.Date, b.Date) })
	previous := time.Time{}
	for _, d := range u.Days {
		if d.Total > u.Peak {
			u.Peak = d.Total
			u.PeakDay = d.Date
		}
		when, _ := time.Parse(time.DateOnly, d.Date)
		if !when.Equal(previous.AddDate(0, 0, 1)) {
			u.Streak = 0
		}
		u.Streak++
		u.LongestStreak = max(u.LongestStreak, u.Streak)
		previous = when
	}
	if previous.AddDate(0, 0, 1).Format(time.DateOnly) < u.Today {
		u.Streak = 0
	}
}

func (s *Service) profileUsage(ctx context.Context, zone *time.Location, now time.Time) (*usageStats, error) {
	u := usageRollup{zone: zone, activity: map[string]*dayUsage{}, models: map[string]*modelUsage{}}
	u.Today = now.In(zone).Format(time.DateOnly)
	if e := u.readChats(ctx, s.db); e != nil {
		return nil, e
	}
	host, account := s, ""
	if s.member != nil {
		host = s.member.host
		account = s.member.id
	}
	if e := u.readAPI(ctx, host.db, account); e != nil {
		return nil, e
	}
	if e := u.readTraining(ctx, s.db); e != nil {
		return nil, e
	}
	u.finish()
	return &u.usageStats, nil
}

func (s *Service) profileStatsHTTP(w http.ResponseWriter, r *http.Request, export bool) (any, error) {
	zone := time.Local
	if name := r.URL.Query().Get("timezone"); name != "" {
		loaded, e := time.LoadLocation(name)
		if e != nil || len(name) > 128 {
			return nil, errors.New("无效的统计时区")
		}
		zone = loaded
	}
	stats, e := s.profileUsage(r.Context(), zone, time.Now())
	if e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	if !export {
		return stats, nil
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="bqtrain-usage.csv"`)
	writer := csv.NewWriter(w)
	_ = writer.Write(
		[]string{
			"date",
			"messages",
			"api_requests",
			"input_tokens",
			"output_tokens",
			"cached_tokens",
			"chat_tokens",
			"api_tokens",
			"total_tokens",
		},
	)
	n := func(v int64) string { return strconv.FormatInt(v, 10) }
	for _, d := range stats.Days {
		if writer.Write(
			[]string{
				d.Date,
				n(d.Messages),
				n(d.APIRequests),
				n(d.Input),
				n(d.Output),
				n(d.Cached),
				n(d.ChatTokens),
				n(d.APITokens),
				n(d.Total),
			},
		) != nil {
			break
		}
	}
	writer.Flush()
	return nil, sent
}
