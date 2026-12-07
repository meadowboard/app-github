package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPoller_ReportsUpdatedIssuesButNotPullRequests(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var sinces []string
	f := &fakeGitHub{handle: func(w http.ResponseWriter, r *http.Request) {
		sinces = append(sinces, r.URL.Query().Get("since"))
		if r.URL.Query().Get("state") != "all" || r.URL.Query().Get("page") != "1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`[{"number":1},{"number":2,"pull_request":{}},{"number":3}]`))
	}}
	rec := &recorder{done: make(chan struct{}, 10)}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Poller{Client: f.client(t), Target: rec, Repositories: []string{"octo/hello"},
		Interval: time.Hour, Now: func() time.Time { return now }}
	go func() {
		<-rec.done
		<-rec.done
		cancel()
	}()
	p.Run(ctx)

	if got := strings.Join(rec.issues, ","); got != "octo/hello#1,octo/hello#3" {
		t.Errorf("issues = %s", got)
	}
	if want := now.Add(-24 * time.Hour).Format(time.RFC3339); len(sinces) != 1 || sinces[0] != want {
		t.Errorf("since = %v, want %s", sinces, want)
	}
}

func TestUpdatedIssues_FollowsPages(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, r *http.Request) {
		var items []string
		if r.URL.Query().Get("page") == "1" {
			for i := 1; i <= 100; i++ {
				items = append(items, fmt.Sprintf(`{"number":%d}`, i))
			}
		} else {
			items = []string{`{"number":101}`}
		}
		_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
	}}
	keys, err := f.client(t).UpdatedIssues(context.Background(), "octo/hello", time.Now(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 101 || len(f.requests) != 2 {
		t.Errorf("got %d keys in %d requests", len(keys), len(f.requests))
	}
}
