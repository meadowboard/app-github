package devlinks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/meadowboard"
)

var (
	itemID  = uuid.MustParse("0193c9e2-0000-7000-8000-000000000001")
	project = uuid.MustParse("0193c9e2-0000-7000-8000-0000000000b1")
	todo    = uuid.MustParse("0193c9e2-0000-7000-8000-0000000000c1")
	done    = uuid.MustParse("0193c9e2-0000-7000-8000-0000000000c2")
)

type memStore struct{ links []Link }

func (m *memStore) PutDevLink(_ context.Context, l Link) error {
	for i, o := range m.links {
		if o.ItemID == l.ItemID && o.Kind == l.Kind && o.Repository == l.Repository && o.Ref == l.Ref {
			m.links[i] = l
			return nil
		}
	}
	m.links = append(m.links, l)
	return nil
}

func (m *memStore) DevLinks(context.Context, uuid.UUID) ([]Link, error) { return m.links, nil }

type msgs struct{}

func (msgs) MergedRationale(pr Link) string { return "merged " + pr.URL }

type api struct {
	mu        sync.Mutex
	status    uuid.UUID
	lookups   map[string]int
	mutations []map[string]any
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/item-refs/"):
		ref := strings.TrimPrefix(r.URL.Path, "/v1/item-refs/")
		a.lookups[ref]++
		if ref != "MDW-12" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"status":404,"reason_key":"item.not_found"}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"item":{"id":%q,"project_id":%q,"status_id":%q,"number":12,"title":"Crash","version":7},"attachments":[],"links":[]}`, itemID, project, a.status)
	case r.URL.Path == "/v1/projects/"+project.String():
		_, _ = fmt.Fprintf(w, `{"project":{"id":%q},"statuses":[{"id":%q,"category":"todo","position":0},{"id":%q,"category":"done","position":1}]}`, project, todo, done)
	case r.URL.Path == "/v1/mutations":
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		a.mutations = append(a.mutations, m)
		_, _ = w.Write([]byte(`{"status":"proposed"}`))
	default:
		http.NotFound(w, r)
	}
}

func newLinker(t *testing.T, status uuid.UUID) (*Linker, *api, *memStore) {
	a := &api{status: status, lookups: map[string]int{}}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	c, err := meadowboard.New(srv.URL + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{}
	return &Linker{Client: c, Store: st, Messages: msgs{}}, a, st
}

func TestPullRequest_LinksTheItemsItNames(t *testing.T) {
	l, a, st := newLinker(t, todo)
	pr := PullRequestEvent{Repository: "octo/hello", Number: 5, URL: "https://github.com/octo/hello/pull/5",
		Title: "Fix the crash", Branch: "mdw-12-crash", Body: "See UTF-8.", State: "open", UpdatedAt: time.Now()}
	for range 2 {
		if err := l.PullRequest(context.Background(), pr); err != nil {
			t.Fatal(err)
		}
	}
	if len(st.links) != 1 || st.links[0].ItemID != itemID || st.links[0].Kind != PullRequest || st.links[0].Ref != "5" {
		t.Fatalf("links = %+v", st.links)
	}
	if a.lookups["UTF-8"] != 1 {
		t.Errorf("a reference that names nothing was looked up %d times, want 1 (cached)", a.lookups["UTF-8"])
	}
	if len(a.mutations) != 0 {
		t.Errorf("an open pull request proposed %v", a.mutations)
	}
}

func TestPullRequest_MergedWithAClosingKeywordProposesDone(t *testing.T) {
	for _, tt := range []struct {
		name    string
		body    string
		status  uuid.UUID
		propose bool
	}{
		{"closes", "Fixes MDW-12", todo, true},
		{"only mentions", "Related to MDW-12", todo, false},
		{"already done", "Fixes MDW-12", done, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l, a, _ := newLinker(t, tt.status)
			err := l.PullRequest(context.Background(), PullRequestEvent{Repository: "octo/hello", Number: 5,
				URL: "https://github.com/octo/hello/pull/5", Title: "Fix the crash", Body: tt.body, State: "merged"})
			if err != nil {
				t.Fatal(err)
			}
			if !tt.propose {
				if len(a.mutations) != 0 {
					t.Errorf("proposed %v", a.mutations)
				}
				return
			}
			if len(a.mutations) != 1 {
				t.Fatalf("got %d mutations", len(a.mutations))
			}
			m := a.mutations[0]
			inner := m["args"].(map[string]any)["mutation"].(map[string]any)
			args := inner["args"].(map[string]any)
			if m["name"] != "createProposal" || inner["name"] != "setStatus" || args["status_id"] != done.String() {
				t.Errorf("mutation = %v", m)
			}
			prs := m["evidence"].(map[string]any)["pull_requests"].([]any)
			if prs[0].(map[string]any)["url"] != "https://github.com/octo/hello/pull/5" || prs[0].(map[string]any)["state"] != "merged" {
				t.Errorf("evidence = %v", m["evidence"])
			}
		})
	}
}

func TestCommitsAndBranches(t *testing.T) {
	l, _, st := newLinker(t, todo)
	ctx := context.Background()
	if err := l.Commits(ctx, []CommitEvent{
		{Repository: "octo/hello", SHA: "abc1234", URL: "https://github.com/c/abc1234", Message: "MDW-12: fix the crash\n\nLonger text"},
		{Repository: "octo/hello", SHA: "def5678", URL: "https://github.com/c/def5678", Message: "Unrelated"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := l.BranchCreated(ctx, "octo/hello", "feature/mdw-12", "https://github.com/octo/hello/tree/feature/mdw-12", time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(st.links) != 2 || st.links[0].Title != "MDW-12: fix the crash" || st.links[1].Kind != Branch {
		t.Errorf("links = %+v", st.links)
	}
}
