package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/meadowboard/sdk-go/extsync"
)

func TestParseIssueKey(t *testing.T) {
	tests := []struct {
		key  string
		repo string
		n    int
		ok   bool
	}{
		{"octo/hello#12", "octo/hello", 12, true},
		{"octo/hello.go#1", "octo/hello.go", 1, true},
		{"octo/hello", "", 0, false},
		{"octo/hello#0", "", 0, false},
		{"octo/hello#x", "", 0, false},
		{"octo#1", "", 0, false},
		{"octo/../x#1", "", 0, false},
		{"octo/a b#1", "", 0, false},
	}
	for _, tt := range tests {
		repo, n, err := ParseIssueKey(tt.key)
		if (err == nil) != tt.ok || repo != tt.repo || n != tt.n {
			t.Errorf("ParseIssueKey(%q) = %q, %d, %v", tt.key, repo, n, err)
		}
	}
}

type fakeGitHub struct {
	requests []string
	bodies   []map[string]any
	handle   func(w http.ResponseWriter, r *http.Request)
}

func (f *fakeGitHub) client(t *testing.T) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-GitHub-Api-Version") == "" {
			t.Errorf("headers = %v", r.Header)
		}
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.bodies = append(f.bodies, b)
		w.Header().Set("Content-Type", "application/json")
		f.handle(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Token: "tok", UserAgent: "test"}
}

const issueJSON = `{"number":12,"html_url":"https://github.com/octo/hello/issues/12","title":"Crash","body":"Steps","state":"closed","state_reason":"not_planned","updated_at":"2026-12-07T10:00:00Z"}`

func TestClient_Issue(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(issueJSON)) }}
	is, err := f.client(t).Issue(context.Background(), "octo/hello#12")
	if err != nil {
		t.Fatal(err)
	}
	want := extsync.Issue{
		Key: "octo/hello#12", Container: "octo/hello", URL: "https://github.com/octo/hello/issues/12",
		State:     extsync.State{Title: "Crash", Body: "Steps", Closed: true, NotPlanned: true},
		UpdatedAt: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
	}
	if *is != want {
		t.Errorf("issue = %+v, want %+v", *is, want)
	}
	if f.requests[0] != "GET /repos/octo/hello/issues/12" {
		t.Errorf("request = %s", f.requests[0])
	}
}

func TestClient_PullRequestsAreNotIssues(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"number":3,"title":"PR","state":"open","pull_request":{}}`))
	}}
	if _, err := f.client(t).Issue(context.Background(), "octo/hello#3"); !errors.Is(err, extsync.ErrIssueNotFound) {
		t.Errorf("err = %v, want ErrIssueNotFound", err)
	}
}

func TestClient_UpdateIssueSendsTheState(t *testing.T) {
	tests := []struct {
		state  extsync.State
		want   string
		reason any
	}{
		{extsync.State{Title: "a"}, "open", nil},
		{extsync.State{Title: "a", Closed: true}, "closed", "completed"},
		{extsync.State{Title: "a", Closed: true, NotPlanned: true}, "closed", "not_planned"},
	}
	for _, tt := range tests {
		f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(issueJSON)) }}
		if _, err := f.client(t).UpdateIssue(context.Background(), "octo/hello#12", tt.state); err != nil {
			t.Fatal(err)
		}
		b := f.bodies[0]
		if f.requests[0] != "PATCH /repos/octo/hello/issues/12" || b["state"] != tt.want || b["state_reason"] != tt.reason || b["title"] != "a" {
			t.Errorf("%+v: sent %s %v", tt.state, f.requests[0], b)
		}
	}
}

func TestClient_CreateClosedIssueClosesItAfterwards(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(issueJSON)) }}
	is, err := f.client(t).CreateIssue(context.Background(), "octo/hello", extsync.State{Title: "Done", Closed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 || f.requests[0] != "POST /repos/octo/hello/issues" || f.requests[1] != "PATCH /repos/octo/hello/issues/12" {
		t.Errorf("requests = %v", f.requests)
	}
	if _, ok := f.bodies[0]["state"]; ok {
		t.Errorf("create sent a state: %v", f.bodies[0])
	}
	if is.Key != "octo/hello#12" {
		t.Errorf("key = %s", is.Key)
	}
}

func TestClient_AddComment(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":4242}`)) }}
	id, err := f.client(t).AddComment(context.Background(), "octo/hello#12", "hi")
	if err != nil || id != "4242" {
		t.Fatalf("id, err = %q, %v", id, err)
	}
	if f.requests[0] != "POST /repos/octo/hello/issues/12/comments" || f.bodies[0]["body"] != "hi" {
		t.Errorf("sent %s %v", f.requests[0], f.bodies[0])
	}
}

func TestClient_Errors(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		status    int
		header    map[string]string
		notFound  bool
		temporary bool
		after     time.Duration
	}{
		{"not found", 404, nil, true, false, 0},
		{"server error", 502, nil, false, true, 0},
		{"too many requests", 429, map[string]string{"Retry-After": "30"}, false, true, 30 * time.Second},
		{"secondary rate limit", 403, map[string]string{"Retry-After": "60"}, false, true, time.Minute},
		{"primary rate limit", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1796637720"}, false, true, 2 * time.Minute},
		{"forbidden", 403, nil, false, false, 0},
		{"unauthorized", 401, nil, false, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(`{"message":"nope"}`))
			}}
			c := f.client(t)
			c.Now = func() time.Time { return now }
			_, err := c.Issue(context.Background(), "octo/hello#12")
			var temp *extsync.TemporaryError
			if errors.Is(err, extsync.ErrIssueNotFound) != tt.notFound || errors.As(err, &temp) != tt.temporary {
				t.Fatalf("err = %v", err)
			}
			if temp != nil && temp.RetryAfter != tt.after {
				t.Errorf("retry after %s, want %s", temp.RetryAfter, tt.after)
			}
			var ge *Error
			if !errors.As(err, &ge) || ge.Status != tt.status {
				t.Errorf("err = %v, want a *Error with status %d", err, tt.status)
			}
		})
	}
}

func TestIssueRepository_FollowsATransfer(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"number":3,"repository_url":"https://api.github.com/repos/octo/elsewhere"}`))
	}}
	if got, err := f.client(t).IssueRepository(context.Background(), "octo/hello#12"); err != nil || got != "octo/elsewhere" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPullRequest(t *testing.T) {
	f := &fakeGitHub{handle: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/octo/hello/pulls/34" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"number":34,"html_url":"https://github.com/octo/hello/pull/34","title":"Fix","body":null,"state":"closed","merged":true,
			"updated_at":"2026-12-07T10:00:00Z","head":{"ref":"fix"},"base":{"repo":{"full_name":"octo/hello"}}}`))
	}}
	c := f.client(t)
	pr, err := c.PullRequest(context.Background(), "octo/hello", 34)
	if err != nil || pr.State != "merged" || pr.Repository != "octo/hello" || pr.Number != 34 || pr.Branch != "fix" {
		t.Errorf("got %+v, %v", pr, err)
	}
	if _, err := c.PullRequest(context.Background(), "octo/hello", 35); !errors.Is(err, extsync.ErrIssueNotFound) {
		t.Errorf("err = %v, want not found", err)
	}
}
