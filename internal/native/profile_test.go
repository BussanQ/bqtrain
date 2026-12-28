package native

import (
	"bytes"
	"encoding/csv"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestOwnerProfilePreferences(t *testing.T) {
	s := testService(t)
	const path = "settings/profile"
	first := agentAPI(t, s, "GET", path, nil, 200)
	if first["shape"] != "circle" || first["revision"] != "" {
		t.Fatal(first)
	}
	agentAPI(t, s, "PUT", path, M{"revision": "", "name": "hello\nthere"}, 400)
	agentAPI(t, s, "PUT", path, M{"revision": "", "shape": "bad"}, 400)
	agentAPI(t, s, "PUT", path, M{"revision": "", "picture": "upload"}, 400)
	update := agentAPI(
		t,
		s,
		"PUT",
		path,
		M{"revision": "", "name": " 本机账户 ", "nickname": "测试员", "shape": "rounded", "greeting": "custom", "text": "下午好"},
		200,
	)
	if update["name"] != "本机账户" || !strings.Contains(s.chatInstructions("", false), "测试员") ||
		strings.Contains(s.chatInstructions("", true), "测试员") {
		t.Fatal(update)
	}
	agentAPI(t, s, "PUT", path, M{"revision": "", "name": "stale"}, 400)
	update = agentAPI(t, s, "PUT", path, M{"revision": update["revision"], "share_nickname": true}, 200)
	if !strings.Contains(s.chatInstructions("", true), "测试员") {
		t.Fatal(update)
	}
	var file bytes.Buffer
	if e := png.Encode(&file, image.NewRGBA(image.Rect(0, 0, 1024, 512))); e != nil {
		t.Fatal(e)
	}
	file.WriteString("private bytes")
	for _, kind := range []string{"avatar", "greeting"} {
		endpoint := "/api/" + path + "/" + kind
		url := endpoint + "?revision=" + str(update, "revision")
		mediaCall(t, s, "PUT", url, []byte("<svg>bad</svg>"), 400)
		update = mediaResponse(t, s, "PUT", url, file.Bytes())
		if update[kind+"_rev"] == nil || update["picture"] != "upload" {
			t.Fatal(update)
		}
		mediaCall(t, s, "DELETE", url, nil, 400)
		img := mediaCall(t, s, "GET", endpoint, nil, 200)
		want := 1024
		if kind == "avatar" {
			want = 512
		}
		size, e := png.DecodeConfig(bytes.NewReader(img.Body.Bytes()))
		if e != nil || size.Width != want || size.Height != want/2 ||
			strings.Contains(img.Body.String(), "private bytes") ||
			!strings.Contains(img.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(e, size)
		}
	}
	v := agentAPI(t, s, "DELETE", path+"/avatar?revision="+str(update, "revision"), nil, 200)
	if v["avatar_rev"] != nil || v["picture"] != "none" || v["greeting_rev"] == nil {
		t.Fatal(v)
	}
	member, identity := workspaceAccount(t, s, "memberprofile")
	other := accountRequest(t, member, identity, "GET", path, nil, 200)
	if other["name"] != "" || other["greeting_rev"] != nil {
		t.Fatal(other)
	}
}

func TestProfileUsageTotals(t *testing.T) {
	s := testService(t)
	member, identity := workspaceAccount(t, s, "profile-user")
	zone, e := time.LoadLocation("America/Los_Angeles")
	if e != nil {
		t.Fatal(e)
	}
	day := time.Date(2025, 3, 10, 0, 4, 0, 0, zone)
	apiStamp := day.AddDate(0, 0, -1)
	if e = s.addAPIUsage(apiStamp, "", "apiModel", M{"prompt_tokens": 30, "completion_tokens": 100, "prompt_tokens_details": M{"cached_tokens": 7}, "private_key": "must not persist"}); e != nil {
		t.Fatal(e)
	}
	if e = s.addAPIUsage(day, identity.ID, "memberModel", M{"input_tokens": 500, "output_tokens": 50}); e != nil {
		t.Fatal(e)
	}
	if e = putThread(s.db, M{"id": "one", "createdAt": day.UnixMilli(), "title": "private", "modelType": "base", "modelId": "chatModel"}); e != nil {
		t.Fatal(e)
	}
	for _, m := range []M{
		{"id": "user", "role": "user", "attachments": []M{{"name": "private"}}, "createdAt": day.AddDate(0, 0, -2).UnixMilli()},
		{"id": "assistant", "role": "assistant", "content": []M{{"type": "tool-call", "toolName": "private"}}, "createdAt": day.UnixMilli(), "metadata": M{"bq": M{"input": 40, "tokens": 10, "cached": 100, "model": "chatModel", "elapsed": 500, "decodeMs": 420, "decodeTps": 25, "firstMs": 80}}},
		{"id": "legacy", "role": "assistant", "createdAt": day.UnixMilli(), "metadata": M{"contextUsage": M{"promptTokens": 5, "completionTokens": 8}, "serverTimings": M{"predicted_per_second": 15}}},
	} {
		m["threadId"] = "one"
		if e = putMessage(s.db, m); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = s.db.Exec(`INSERT INTO bq_train_runs(id,media,started,record,config) VALUES('a',0,1,'{"model_name":"runs","final_step":20,"duration_seconds":300,"status":"completed"}','{}');
 INSERT INTO bq_train_metrics(id,step,point) VALUES('a',10,'{"num_tokens":400,"loss":1.5}'),('a',20,'{"num_tokens":800,"loss":2.5}')`); e != nil {
		t.Fatal(e)
	}
	data, e := s.profileUsage(t.Context(), zone, day)
	if e != nil {
		t.Fatal(e)
	}
	if data.Messages != 3 || data.LongestChat != 3 || data.Chats != 1 || data.Total != 193 || data.Input != 75 ||
		data.Cached != 47 ||
		data.Peak != 130 ||
		data.PeakDay != "2025-03-09" ||
		data.APITokens != 130 ||
		data.ChatTokens != 63 ||
		data.Streak != 3 ||
		data.LongestStreak != 3 ||
		data.Tools != 1 ||
		data.Attachments != 1 ||
		data.BestSpeed != 25 ||
		data.AverageSpeed != 20 ||
		data.First != 80 ||
		len(data.Models) != 2 ||
		data.Models[0].Name != "apiModel" ||
		strings.Contains(encode(data), "private") {
		t.Fatal(encode(data))
	}
	if got := data.Training; got.Tokens != 800 || got.Completed != 1 || got.Steps != 20 || got.BestLoss == nil ||
		*got.BestLoss != 1.5 ||
		got.Seconds != 300 {
		t.Fatal(got)
	}
	inactive, e := s.profileUsage(t.Context(), zone, day.AddDate(0, 0, 2))
	if e != nil || inactive.Streak != 0 || inactive.LongestStreak != 3 {
		t.Fatal(e, inactive)
	}
	memberData := accountRequest(t, member, identity, "GET", "settings/profile/stats", nil, 200)
	if num(memberData, "total") != 550 || num(memberData, "chats") != 0 ||
		strings.Contains(encode(memberData), "apiModel") {
		t.Fatal(memberData)
	}
	out := mediaCall(t, s, "GET", "/api/settings/profile/stats/export?timezone=America%2FLos_Angeles", nil, 200)
	values, e := csv.NewReader(out.Body).ReadAll()
	if e != nil || len(values) != 4 || strings.Join(values[2], ",") != "2025-03-09,0,1,30,100,7,0,130,130" {
		t.Fatal(e, values)
	}
	mediaCall(t, s, "GET", "/api/settings/profile/stats?timezone=unknown/fixture", nil, 400)
}
func TestProfileUsagePublicBoundary(t *testing.T) {
	s := testService(t)
	stats := M{"prompt_tokens": 8, "completion_tokens": 12, "private": "credentials"}
	for _, v := range []struct {
		grant        apiGrant
		path, status string
	}{
		{apiGrant{preview: true}, "/v1/chat/completions", "completed"},
		{apiGrant{}, countPath, "completed"},
		{apiGrant{}, "/v1/chat/completions", "failed"},
		{apiGrant{}, "/v1/messages", "completed"},
		{apiGrant{}, "/v1/responses", "completed"},
	} {
		s.trackAPI(v.grant, randomID(), v.path, "example")(v.status, stats)
	}
	data := agentAPI(t, s, "GET", "settings/profile/stats", nil, 200)
	if num(data, "api_requests") != 2 || num(data, "total") != 40 || strings.Contains(encode(data), "credentials") {
		t.Fatal(data)
	}
}
