package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub is the part of the GitHub REST API the app uses, for one
// repository, kept in memory.
type fakeGitHub struct {
	URL   string
	repo  string
	login string
	token string

	mu       sync.Mutex
	issues   map[int]*fakeIssue
	next     int
	comments []fakeComment
}

type fakeIssue struct {
	Number      int       `json:"number"`
	HTMLURL     string    `json:"html_url"`
	Title       string    `json:"title"`
	Body        *string   `json:"body"`
	State       string    `json:"state"`
	StateReason *string   `json:"state_reason"`
	UpdatedAt   time.Time `json:"updated_at"`
	User        fakeUser  `json:"user"`

	RepositoryURL string `json:"repository_url"`
}

type fakeUser struct {
	Login string `json:"login"`
}

type fakeComment struct {
	ID      int64    `json:"id"`
	Issue   int      `json:"-"`
	Body    string   `json:"body"`
	HTMLURL string   `json:"html_url"`
	User    fakeUser `json:"user"`
}

func startFakeGitHub(t *testing.T, repo, login, token string) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{repo: repo, login: login, token: token, issues: map[int]*fakeIssue{}, next: 1}
	mux := http.NewServeMux()
	prefix := "/repos/" + repo + "/issues"
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, fakeUser{Login: login})
	})
	mux.HandleFunc("GET "+prefix, func(w http.ResponseWriter, r *http.Request) {
		since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
		g.mu.Lock()
		defer g.mu.Unlock()
		out := []*fakeIssue{}
		for n := 1; n < g.next; n++ {
			if is := g.issues[n]; is != nil && !is.UpdatedAt.Before(since) {
				out = append(out, is)
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST "+prefix, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Title == "" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"})
			return
		}
		is := g.Open(in.Title, in.Body, login)
		writeJSON(w, http.StatusCreated, is)
	})
	mux.HandleFunc("GET "+prefix+"/{n}", func(w http.ResponseWriter, r *http.Request) {
		is, ok := g.Issue(r.PathValue("n"))
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, is)
	})
	mux.HandleFunc("PATCH "+prefix+"/{n}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Title       *string `json:"title"`
			Body        *string `json:"body"`
			State       *string `json:"state"`
			StateReason *string `json:"state_reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Problems parsing JSON"})
			return
		}
		is, ok := g.Edit(r.PathValue("n"), func(is *fakeIssue) {
			if in.Title != nil {
				is.Title = *in.Title
			}
			if in.Body != nil {
				is.Body = in.Body
			}
			if in.State != nil {
				is.State = *in.State
				is.StateReason = in.StateReason
			}
		})
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, is)
	})
	mux.HandleFunc("POST "+prefix+"/{n}/comments", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Body == "" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"})
			return
		}
		n, _ := strconv.Atoi(r.PathValue("n"))
		writeJSON(w, http.StatusCreated, g.Comment(n, in.Body, login))
	})
	mux.HandleFunc("GET /repos/"+repo+"/pulls/77", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"number": 77, "html_url": "https://github.com/" + repo + "/pull/77", "title": "Keep the session alive",
			"state": "open", "merged": false, "updated_at": time.Now().UTC(),
			"head": map[string]any{"ref": "session"}, "base": map[string]any{"repo": map[string]any{"full_name": repo}},
		})
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	g.URL = srv.URL
	return g
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Open opens an issue, as login.
func (g *fakeGitHub) Open(title, body, login string) fakeIssue {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.next
	g.next++
	is := &fakeIssue{
		Number: n, HTMLURL: fmt.Sprintf("https://github.com/%s/issues/%d", g.repo, n),
		Title: title, Body: &body, State: "open", UpdatedAt: time.Now().UTC(), User: fakeUser{Login: login},
		RepositoryURL: "https://api.github.com/repos/" + g.repo,
	}
	g.issues[n] = is
	return *is
}

// Issue returns a copy of issue n.
func (g *fakeGitHub) Issue(n string) (fakeIssue, bool) {
	num, err := strconv.Atoi(n)
	if err != nil {
		return fakeIssue{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	is := g.issues[num]
	if is == nil {
		return fakeIssue{}, false
	}
	return *is, true
}

// Edit changes issue n.
func (g *fakeGitHub) Edit(n string, f func(*fakeIssue)) (fakeIssue, bool) {
	num, err := strconv.Atoi(n)
	if err != nil {
		return fakeIssue{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	is := g.issues[num]
	if is == nil {
		return fakeIssue{}, false
	}
	f(is)
	is.UpdatedAt = time.Now().UTC()
	return *is, true
}

// Comment adds a comment to issue n, as login.
func (g *fakeGitHub) Comment(n int, body, login string) fakeComment {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := fakeComment{
		ID: int64(1000 + len(g.comments)), Issue: n, Body: body, User: fakeUser{Login: login},
		HTMLURL: fmt.Sprintf("https://github.com/%s/issues/%d#issuecomment-%d", g.repo, n, 1000+len(g.comments)),
	}
	g.comments = append(g.comments, c)
	return c
}

// Comments returns the comments on issue n that contain text.
func (g *fakeGitHub) Comments(n int, text string) []fakeComment {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []fakeComment
	for _, c := range g.comments {
		if c.Issue == n && strings.Contains(c.Body, text) {
			out = append(out, c)
		}
	}
	return out
}

// Count returns how many issues there are.
func (g *fakeGitHub) Count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.issues)
}

// HasTitle reports whether an issue has the title.
func (g *fakeGitHub) HasTitle(title string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, is := range g.issues {
		if is.Title == title {
			return true
		}
	}
	return false
}
