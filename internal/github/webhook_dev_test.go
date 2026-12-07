package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/meadowboard/app-github/internal/devlinks"
)

type devRecorder struct {
	prs      []devlinks.PullRequestEvent
	branches []string
	commits  []devlinks.CommitEvent
	done     chan struct{}
}

func (r *devRecorder) PullRequest(_ context.Context, pr devlinks.PullRequestEvent) error {
	r.prs = append(r.prs, pr)
	r.done <- struct{}{}
	return nil
}

func (r *devRecorder) BranchCreated(_ context.Context, repo, branch, url string, _ time.Time) error {
	r.branches = append(r.branches, repo+" "+branch+" "+url)
	r.done <- struct{}{}
	return nil
}

func (r *devRecorder) Commits(_ context.Context, c []devlinks.CommitEvent) error {
	r.commits = append(r.commits, c...)
	r.done <- struct{}{}
	return nil
}

func TestWebhook_DevEvents(t *testing.T) {
	repo := `"repository":{"full_name":"octo/hello","html_url":"https://github.com/octo/hello"}`
	tests := []struct {
		name   string
		event  string
		body   string
		status int
		check  func(t *testing.T, r *devRecorder)
	}{
		{"merged pull request", "pull_request", `{"action":"closed",` + repo + `,"pull_request":{"number":5,"html_url":"https://github.com/octo/hello/pull/5","title":"Fix","body":"Fixes MDW-1","state":"closed","merged":true,"head":{"ref":"mdw-1"}}}`, 202,
			func(t *testing.T, r *devRecorder) {
				if len(r.prs) != 1 || r.prs[0].State != "merged" || r.prs[0].Branch != "mdw-1" || r.prs[0].Body != "Fixes MDW-1" {
					t.Errorf("prs = %+v", r.prs)
				}
			}},
		{"labeled pull request", "pull_request", `{"action":"labeled",` + repo + `,"pull_request":{"number":5}}`, 204, nil},
		{"push", "push", `{` + repo + `,"commits":[{"id":"abc","message":"MDW-1","url":"https://github.com/c/abc","distinct":true},{"id":"old","distinct":false}]}`, 202,
			func(t *testing.T, r *devRecorder) {
				if len(r.commits) != 1 || r.commits[0].SHA != "abc" {
					t.Errorf("commits = %+v", r.commits)
				}
			}},
		{"branch", "create", `{` + repo + `,"ref":"feature/mdw 1","ref_type":"branch"}`, 202,
			func(t *testing.T, r *devRecorder) {
				if len(r.branches) != 1 || r.branches[0] != "octo/hello feature/mdw 1 https://github.com/octo/hello/tree/feature/mdw%201" {
					t.Errorf("branches = %q", r.branches)
				}
			}},
		{"tag", "create", `{` + repo + `,"ref":"v1","ref_type":"tag"}`, 204, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &devRecorder{done: make(chan struct{}, 1)}
			h := &Webhook{Secret: "s", Target: &recorder{}, Links: rec}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.Start(ctx)
			req := httptest.NewRequest(http.MethodPost, "/hooks/github", strings.NewReader(tt.body))
			req.Header.Set("X-GitHub-Event", tt.event)
			req.Header.Set("X-Hub-Signature-256", sign("s", tt.body))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			if tt.check == nil {
				return
			}
			select {
			case <-rec.done:
			case <-time.After(time.Second):
				t.Fatal("nothing reached the linker")
			}
			tt.check(t, rec)
		})
	}
}

func TestWebhook_DevEventsIgnoredWithoutLinks(t *testing.T) {
	h := &Webhook{Secret: "s", Target: &recorder{}}
	body := `{"repository":{"full_name":"octo/hello"},"ref":"b","ref_type":"branch"}`
	req := httptest.NewRequest(http.MethodPost, "/hooks/github", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "create")
	req.Header.Set("X-Hub-Signature-256", sign("s", body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 204 {
		t.Errorf("status = %d", w.Code)
	}
}
