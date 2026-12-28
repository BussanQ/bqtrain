package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTranslationSegments(t *testing.T) {
	for _, text := range []string{"1\r\n00:00:01,000 --> 00:00:02,500\r\nFirst line\r\nSecond line\r\n\r\n2\r\n00:00:06,020 --> 00:00:07,300\r\nAfter\r\n", "WEBVTT\n\nNOTE some notes\n\nspeaker-1\n00:03.000 --> 00:07.500 align:start\nFirst line\nSecond line\n\n00:08.000 --> 00:12.000\nAfter", "First line\nAfter"} {
		format := "image"
		if strings.HasPrefix(text, "1") {
			format = "srt"
		} else if strings.HasPrefix(text, "WEBVTT") {
			format = "vtt"
		}
		plan, e := planTranslation(text, format, 240)
		if e != nil || len(plan.parts) != 2 {
			t.Fatal(e, plan)
		}
		var buffer strings.Builder
		for i, v := range []string{"第一", "第二"} {
			value, e := plan.content(i, v)
			if e != nil {
				t.Fatal(e)
			}
			buffer.WriteString(value)
		}
		buffer.WriteString(plan.tail)
		expected := strings.ReplaceAll(
			strings.ReplaceAll(text, "First line"+plan.lineBreak+"Second line", "第一"),
			"After",
			"第二",
		)
		expected = strings.ReplaceAll(expected, "First line", "第一")
		if got := strings.ReplaceAll(buffer.String(), "\n", plan.lineBreak); got != expected {
			t.Fatalf("want %q got %q", expected, got)
		}
	}
	if _, e := translationArray(`["one"]`, 2); e == nil {
		t.Fatal("unaligned result")
	}
	text := strings.Repeat("一个句子。下一段\n\n", 100)
	plan, e := planTranslation(text, "text", 136)
	if e != nil || len(plan.parts) < 2 {
		t.Fatal(e)
	}
	output := ""
	for i, seg := range plan.parts {
		v, _ := plan.content(i, seg.text)
		output += v
	}
	if output+plan.tail != text {
		t.Fatal("lost whitespace")
	}
}

func TestTranslationDispatch(t *testing.T) {
	s := testService(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
			return
		}
		if req["stream"] == true {
			fmt.Fprint(
				w,
				"data: {\"choices\":[{\"delta\":{\"content\":\"早安\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
			)
			return
		}
		content := str(obj(list(req["messages"])[1]), "content")
		if content != `["Hello","Bye"]` {
			t.Error("unexpected input", content)
		}
		respond(w, 200, M{"choices": []M{{"message": M{"content": `["你好","再见"]`}}}})
	}))
	defer fake.Close()
	s.models = []*server{{id: "local", base: fake.URL}}
	detect := agentAPI(t, s, "POST", "chat/detect-language", M{"text": "你好，这是简体中文的句子"}, 200)
	if detect["language"] != "zh-CN" {
		t.Fatal(detect)
	}
	dispatch := func(text, kind string) string {
		req := httptest.NewRequest(
			"POST",
			"/api/chat/translation",
			strings.NewReader(
				encode(M{"model": "local", "format": kind, "text": text, "prompt": "translate", "max_tokens": 512}),
			),
		)
		req.Header.Set("Content-Type", "application/json")
		raw := workspaceCall(t, s, req, 200).Body.String()
		if !strings.Contains(raw, `"complete":true`) {
			t.Fatal(raw)
		}
		return raw
	}
	if !strings.Contains(dispatch("Good morning", "text"), "早安") {
		t.Fatal("translation missing")
	}
	srt := "1\n00:00:00,000 --> 00:00:01,000\nHello\n\n2\n00:00:02,000 --> 00:00:03,000\nBye"
	if !strings.Contains(dispatch(srt, "srt"), "你好\\n\\n2\\n00:00:02,000") {
		t.Fatal("cue corrupt")
	}
}
