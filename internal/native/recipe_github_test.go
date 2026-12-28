package native

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRecipeGithubProgress(t *testing.T) {
	var requests []string
	var states []M
	var waits []time.Duration
	j := &recipeJob{changed: make(chan struct{}), target: 1, batchSize: 1, started: now()}
	reader := &githubReader{
		token: "fixture-only",
		emit:  func(info M) { j.seedProgress(info); states = append(states, info) },
		wait:  func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return nil },
		get: func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" || r.URL.Host != "api.github.com" ||
				r.Header.Get("Authorization") != "Bearer fixture-only" {
				t.Fatal("origin or token changed")
			}
			requests = append(requests, r.URL.Path)
			res := &http.Response{StatusCode: 200, Header: http.Header{}}
			res.Header.Set("X-RateLimit-Remaining", "10")
			body := ""
			switch len(requests) {
			case 1:
				res.StatusCode = 429
				res.Header.Set("Retry-After", "3")
			case 2:
				body = `[{"title":"My issue","number":43,"comments":1,"url":"https://example.org","user":{"login":"tester"}}]`
			case 3:
				body = `[{"user":{"login":"reader"},"body":"hello"}]`
			default:
				t.Fatal("unexpected page")
			}
			res.Body = io.NopCloser(strings.NewReader(body))
			return res, nil
		},
	}
	data, e := reader.seeds(t.Context(), M{"repos": []any{"example/repo"}, "item_types": []any{"issues"}}, 1)
	if e != nil || len(data) != 1 || data[0]["comments"] != "reader: hello" || len(waits) != 1 ||
		waits[0] != 3*time.Second {
		t.Fatal(e, data, waits)
	}
	if !slices.Equal(
		requests,
		[]string{"/repos/example/repo/issues", "/repos/example/repo/issues", "/repos/example/repo/issues/43/comments"},
	) {
		t.Fatal(requests)
	}
	snapshot := j.snapshot()
	final := obj(snapshot["source_progress"])
	if str(final, "status") != "completed" || num(final, "comments_fetched") != 1 || num(final, "rate_remaining") != 10 ||
		num(final, "fetched") != 1 ||
		final["retry_at"] != nil ||
		states[1]["status"] != "rate_limited" ||
		states[1]["retry_at"] == nil ||
		strings.Contains(encode(snapshot), "fixture-only") {
		t.Fatal(snapshot, states)
	}
}
func TestRecipeGithubCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	reader := githubReader{
		emit: func(v M) {
			if str(v, "status") == "rate_limited" {
				cancel()
			}
		},
		get: func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: 403,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("secondary rate limit")),
			}, nil
		}}
	_, e := reader.seeds(ctx, M{"repos": []any{"example/repo"}, "item_types": []any{"issues"}}, 1)
	if !errors.Is(e, context.Canceled) || calls != 1 || reader.status["status"] != "cancelled" {
		t.Fatal(e, reader.status)
	}
	permission := &http.Response{
		StatusCode: 403,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("not permitted")),
	}
	if _, limited := githubRetry(permission, time.Now(), 0); limited {
		t.Fatal("retried unrelated permission error")
	}
	epoch := time.Unix(100, 0)
	h := http.Header{}
	h.Set("X-RateLimit-Remaining", "0")
	h.Set("X-RateLimit-Reset", "161")
	if duration, ok := githubRetry(&http.Response{StatusCode: 403, Header: h}, epoch, 0); !ok ||
		duration != 62*time.Second {
		t.Fatal(duration)
	}
}
