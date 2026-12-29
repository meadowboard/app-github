package tools

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/apptools"
	"github.com/meadowboard/sdk-go/devlinks"
	"github.com/meadowboard/sdk-go/extsync"
	"github.com/meadowboard/sdk-go/mutations"
	"github.com/meadowboard/sdk-go/webhooks"

	"github.com/meadowboard/app-github/internal/github"
	"github.com/meadowboard/app-github/internal/messages"
)

const (
	item    = "0193c9e2-0000-7000-8000-000000000001"
	project = "0193c9e2-0000-7000-8000-0000000000b1"
	hidden  = "0193c9e2-0000-7000-8000-000000000009"
)

var key = []byte("a signing key made for this test")

type fake struct {
	link *extsync.Link
	dev  []devlinks.Link

	requested []extsync.LinkRequest
	result    *extsync.LinkResult
	linkErr   error

	inRepo   string
	pr       *devlinks.PullRequestEvent
	ghErr    error
	ghCalls  int
	prLinked []devlinks.PullRequestEvent
}

func (f *fake) LinkByItem(context.Context, uuid.UUID) (*extsync.Link, error) { return f.link, nil }
func (f *fake) DevLinks(context.Context, uuid.UUID) ([]devlinks.Link, error) { return f.dev, nil }
func (f *fake) RequestLink(_ context.Context, r extsync.LinkRequest) (*extsync.LinkResult, error) {
	f.requested = append(f.requested, r)
	return f.result, f.linkErr
}
func (f *fake) LinkPullRequest(_ context.Context, _ uuid.UUID, pr devlinks.PullRequestEvent) error {
	f.prLinked = append(f.prLinked, pr)
	return nil
}
func (f *fake) IssueRepository(context.Context, string) (string, error) {
	f.ghCalls++
	return f.inRepo, f.ghErr
}
func (f *fake) PullRequest(context.Context, string, int) (*devlinks.PullRequestEvent, error) {
	f.ghCalls++
	return f.pr, f.ghErr
}

func newFake() *fake {
	return &fake{
		inRepo: "octo/hello",
		result: &extsync.LinkResult{State: extsync.Linked, Issue: &extsync.Issue{Key: "octo/hello#12", URL: "https://github.com/octo/hello/issues/12"}},
		pr:     &devlinks.PullRequestEvent{Repository: "octo/hello", Number: 34, URL: "https://github.com/octo/hello/pull/34", State: "open"},
	}
}

type answer struct {
	Content           []struct{ Text string }
	StructuredContent json.RawMessage
	IsError           bool
}

// call calls a tool the way Meadowboard does. The API only knows item, and
// only for the call's token.
func call(t *testing.T, f *fake, tool, args string) answer {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mbc_x" {
			t.Errorf("Authorization = %q, want the call's token", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/items/"+item {
			_, _ = fmt.Fprintf(w, `{"item":{"id":%q,"project_id":%q},"attachments":[],"links":[]}`, item, project)
			return
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"status":404,"reason_key":"item.not_found"}`)
	}))
	defer api.Close()
	m, err := messages.New("en")
	if err != nil {
		t.Fatal(err)
	}
	v, err := webhooks.NewVerifier(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	h := &apptools.Handler{Verifier: v, BaseURL: api.URL + "/v1", Logger: slog.New(slog.DiscardHandler),
		Tools: (&Tools{Links: f, Issues: f, PullRequests: f, GitHub: f, Messages: m,
			Routes: []extsync.Route{
				{ProjectID: uuid.MustParse(project), Container: "octo/hello"},
				{ProjectID: uuid.MustParse(hidden), Container: "octo/secret"},
			}}).All()}

	const id = "0193c9e2-0000-7000-8000-0000000000f1"
	body := `{"call_id":"` + id + `","tool":"` + tool + `","arguments":` + args + `,"actor_id":"` + id + `","on_behalf_of_actor_id":"` + id + `","access_token":"mbc_x"}`
	ts := fmt.Sprint(time.Now().Unix())
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "." + body))
	r := httptest.NewRequest(http.MethodPost, "/mcp/tools", strings.NewReader(body))
	r.Header.Set(webhooks.HeaderID, id)
	r.Header.Set(webhooks.HeaderTimestamp, ts)
	r.Header.Set(webhooks.HeaderSignature, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var a answer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != http.StatusOK || len(a.Content) != 1 {
		t.Fatalf("answer = %d %s", w.Code, w.Body)
	}
	return a
}

func TestGetLinks(t *testing.T) {
	f := newFake()
	f.link = &extsync.Link{State: extsync.Linked, IssueKey: "octo/hello#12", IssueURL: "https://github.com/octo/hello/issues/12"}
	f.dev = []devlinks.Link{{Kind: devlinks.PullRequest, Repository: "octo/hello", Ref: "34", Title: "Fix", State: "merged", URL: "https://github.com/octo/hello/pull/34"}}
	want := `{"issue":{"key":"octo/hello#12","url":"https://github.com/octo/hello/issues/12","state":"linked"},` +
		`"links":[{"kind":"pull_request","repository":"octo/hello","ref":"34","title":"Fix","state":"merged","url":"https://github.com/octo/hello/pull/34"}]}`
	if a := call(t, f, "get_links", `{"item_id":"`+item+`"}`); a.IsError || string(a.StructuredContent) != want || a.Content[0].Text != want {
		t.Errorf("answer = %+v\nstructured %s", a, a.StructuredContent)
	}

	// A link that ended isn't shown.
	f.link.State, f.dev = extsync.Unlinked, nil
	if a := call(t, f, "get_links", `{"item_id":"`+item+`"}`); string(a.StructuredContent) != `{"issue":null,"links":[]}` {
		t.Errorf("structured = %s", a.StructuredContent)
	}
}

func TestLinkIssue(t *testing.T) {
	f := newFake()
	a := call(t, f, "link_issue", `{"item_id":"`+item+`","issue":"Octo/Hello#12"}`)
	if a.IsError || !strings.Contains(string(a.StructuredContent), `"status":"applied"`) {
		t.Errorf("answer = %+v %s", a, a.StructuredContent)
	}
	// The repository is spelled as the route does, so webhooks match it.
	if len(f.requested) != 1 || f.requested[0].Container != "octo/hello" || f.requested[0].IssueKey != "octo/hello#12" || f.requested[0].ItemID.String() != item {
		t.Errorf("requested = %+v", f.requested)
	}

	f.result.State, f.result.ProposalID = extsync.Pending, uuid.MustParse(hidden)
	a = call(t, f, "link_issue", `{"item_id":"`+item+`","issue":"octo/hello#12"}`)
	if a.IsError || !strings.Contains(string(a.StructuredContent), `"status":"proposed","proposal_id":"`+hidden+`"`) || !strings.Contains(a.Content[0].Text, "approval") {
		t.Errorf("answer = %+v %s", a, a.StructuredContent)
	}
}

func TestLinkPullRequest(t *testing.T) {
	f := newFake()
	a := call(t, f, "link_pull_request", `{"item_id":"`+item+`","pull_request":"octo/hello#34"}`)
	if a.IsError || len(f.prLinked) != 1 || f.prLinked[0].Number != 34 {
		t.Errorf("answer = %+v, linked %+v", a, f.prLinked)
	}
}

func TestTools_Refuse(t *testing.T) {
	for name, c := range map[string]struct {
		tool, args string
		change     func(*fake)
		reason     string
		asksGitHub bool
	}{
		"links of an item the caller can't see":     {"get_links", `{"item_id":"` + hidden + `"}`, nil, "item.not_found", false},
		"an issue for an item the caller can't see": {"link_issue", `{"item_id":"` + hidden + `","issue":"octo/secret#1"}`, nil, "item.not_found", false},
		"a pull request for such an item":           {"link_pull_request", `{"item_id":"` + hidden + `","pull_request":"octo/secret#1"}`, nil, "item.not_found", false},
		"an issue of another project's repository":  {"link_issue", `{"item_id":"` + item + `","issue":"octo/secret#1"}`, nil, "github.repository_not_connected", false},
		"a pull request of such a repository":       {"link_pull_request", `{"item_id":"` + item + `","pull_request":"octo/secret#1"}`, nil, "github.repository_not_connected", false},
		"a reference without a repository":          {"link_issue", `{"item_id":"` + item + `","issue":"#1"}`, nil, "github.reference_invalid", false},
		"an issue transferred elsewhere":            {"link_issue", `{"item_id":"` + item + `","issue":"octo/hello#12"}`, func(f *fake) { f.inRepo = "octo/secret" }, "github.issue_not_found", true},
		"a pull request now elsewhere": {"link_pull_request", `{"item_id":"` + item + `","pull_request":"octo/hello#34"}`,
			func(f *fake) { f.pr.Repository = "octo/secret" }, "github.pull_request_not_found", true},
		"a missing pull request": {"link_pull_request", `{"item_id":"` + item + `","pull_request":"octo/hello#35"}`,
			func(f *fake) { f.ghErr = extsync.ErrIssueNotFound }, "github.pull_request_not_found", true},
		"GitHub being down": {"link_pull_request", `{"item_id":"` + item + `","pull_request":"octo/hello#35"}`,
			func(f *fake) { f.ghErr = extsync.Temporary(io.EOF, 0) }, "github.unavailable", true},
		"a token without access": {"link_pull_request", `{"item_id":"` + item + `","pull_request":"octo/hello#35"}`,
			func(f *fake) { f.ghErr = &github.Error{Status: 403} }, "github.forbidden", true},
		"an issue linked already": {"link_issue", `{"item_id":"` + item + `","issue":"octo/hello#12"}`,
			func(f *fake) { f.linkErr = extsync.ErrIssueLinked }, "github.issue_linked", true},
		"an item linked already": {"link_issue", `{"item_id":"` + item + `","issue":"octo/hello#12"}`,
			func(f *fake) { f.linkErr = extsync.ErrItemLinked }, "github.item_linked", true},
		"a paused agent": {"link_issue", `{"item_id":"` + item + `","issue":"octo/hello#12"}`,
			func(f *fake) {
				f.linkErr = &mutations.ResultError{Status: mutations.Rejected, ReasonKey: "agent.paused"}
			}, "agent.paused", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			if c.change != nil {
				c.change(f)
			}
			a := call(t, f, c.tool, c.args)
			if !a.IsError || !strings.Contains(a.Content[0].Text, c.reason) {
				t.Errorf("answer = %+v, want %s", a, c.reason)
			}
			if (f.ghCalls > 0) != c.asksGitHub {
				t.Errorf("GitHub was asked %d times", f.ghCalls)
			}
			if len(f.prLinked) != 0 {
				t.Errorf("linked %+v", f.prLinked)
			}
		})
	}
}
