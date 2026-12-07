package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meadowboard/sdk-go/extsync"
)

type recorder struct {
	mu       sync.Mutex
	issues   []string
	comments []extsync.Comment
	done     chan struct{}
}

func (r *recorder) IssueChanged(_ context.Context, key string) error {
	r.mu.Lock()
	r.issues = append(r.issues, key)
	r.mu.Unlock()
	r.done <- struct{}{}
	return nil
}

func (r *recorder) CommentAdded(_ context.Context, c extsync.Comment) error {
	r.mu.Lock()
	r.comments = append(r.comments, c)
	r.mu.Unlock()
	r.done <- struct{}{}
	return nil
}

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	// The example from GitHub's documentation.
	if !VerifySignature("It's a Secret to Everybody", "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17", []byte("Hello, World!")) {
		t.Error("the documented example doesn't verify")
	}
	for _, tt := range []struct{ secret, header string }{
		{"s", "sha256=00"},
		{"s", sign("other", "body")},
		{"s", strings.TrimPrefix(sign("s", "body"), "sha256=")},
		{"s", "sha1=" + strings.TrimPrefix(sign("s", "body"), "sha256=")},
		{"", sign("", "body")},
		{"s", "sha256=zz"},
	} {
		if VerifySignature(tt.secret, tt.header, []byte("body")) {
			t.Errorf("VerifySignature(%q, %q) = true", tt.secret, tt.header)
		}
	}
}

func TestWebhook(t *testing.T) {
	const secret = "shh"
	issue := `"repository":{"full_name":"octo/hello"},"issue":{"number":12,"title":"Crash","state":"open"}`
	tests := []struct {
		name    string
		event   string
		body    string
		sig     string // default: a valid signature
		status  int
		issues  []string
		comment *extsync.Comment
	}{
		{name: "edited issue", event: "issues", body: `{"action":"edited",` + issue + `}`, status: 202, issues: []string{"octo/hello#12"}},
		{name: "labeled issue", event: "issues", body: `{"action":"labeled",` + issue + `}`, status: 204},
		{name: "ping", event: "ping", body: `{"zen":"Keep it simple."}`, status: 204},
		{name: "bad signature", event: "issues", body: `{"action":"edited",` + issue + `}`, sig: "sha256=00", status: 401},
		{name: "malformed", event: "issues", body: `{`, status: 400},
		{name: "pull request", event: "issues", body: `{"action":"edited","repository":{"full_name":"octo/hello"},"issue":{"number":3,"pull_request":{}}}`, status: 204},
		{name: "bad repository", event: "issues", body: `{"action":"edited","repository":{"full_name":"../x"},"issue":{"number":3}}`, status: 204},
		{
			name: "comment", event: "issue_comment", status: 202,
			body:    `{"action":"created",` + issue + `,"comment":{"id":77,"body":"Same","html_url":"https://github.com/c/77","user":{"login":"grace"}}}`,
			comment: &extsync.Comment{Key: "77", IssueKey: "octo/hello#12", Author: "grace", Body: "Same", URL: "https://github.com/c/77"},
		},
		{
			name: "own comment", event: "issue_comment", status: 202,
			body:    `{"action":"created",` + issue + `,"comment":{"id":78,"body":"x","user":{"login":"Meadowboard-Bot"}}}`,
			comment: &extsync.Comment{Key: "78", IssueKey: "octo/hello#12", Author: "Meadowboard-Bot", Body: "x", Mine: true},
		},
		{name: "edited comment", event: "issue_comment", body: `{"action":"edited",` + issue + `,"comment":{"id":77}}`, status: 204},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{done: make(chan struct{}, 1)}
			h := &Webhook{Secret: secret, Target: rec, Self: func() string { return "meadowboard-bot" }}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.Start(ctx)

			req := httptest.NewRequest(http.MethodPost, "/hooks/github", strings.NewReader(tt.body))
			req.Header.Set("X-GitHub-Event", tt.event)
			sig := tt.sig
			if sig == "" {
				sig = sign(secret, tt.body)
			}
			req.Header.Set("X-Hub-Signature-256", sig)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			if tt.status == 202 {
				select {
				case <-rec.done:
				case <-time.After(time.Second):
					t.Fatal("the change never reached the target")
				}
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if strings.Join(rec.issues, ",") != strings.Join(tt.issues, ",") {
				t.Errorf("issues = %v, want %v", rec.issues, tt.issues)
			}
			if tt.comment == nil && len(rec.comments) > 0 || tt.comment != nil && (len(rec.comments) != 1 || rec.comments[0] != *tt.comment) {
				t.Errorf("comments = %+v, want %+v", rec.comments, tt.comment)
			}
		})
	}
}
