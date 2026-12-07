package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/meadowboard/sdk-go/extsync"

	"github.com/meadowboard/app-github/internal/devlinks"
)

// Target receives the changes GitHub reports. extsync.Syncer implements it.
type Target interface {
	IssueChanged(ctx context.Context, key string) error
	CommentAdded(ctx context.Context, c extsync.Comment) error
}

// Links receives the pull requests, branches and commits GitHub reports.
// devlinks.Linker implements it.
type Links interface {
	PullRequest(ctx context.Context, pr devlinks.PullRequestEvent) error
	BranchCreated(ctx context.Context, repo, branch, url string, at time.Time) error
	Commits(ctx context.Context, commits []devlinks.CommitEvent) error
}

// Webhook receives GitHub webhook deliveries for issues, issue comments,
// pull requests, pushes and new branches.
// It verifies each delivery's X-Hub-Signature-256, answers at once and
// hands the change to Target in the background, one at a time.
type Webhook struct {
	// Secret is the webhook's secret, as entered on GitHub.
	Secret string
	Target Target
	// Links, when set, receives pull requests, branches and commits.
	Links Links
	// Self returns the app's own GitHub login, so its own comments aren't
	// copied back. It may return "" when unknown.
	Self   func() string
	Logger *slog.Logger

	jobs chan func(context.Context)
}

// MaxBody is the largest delivery accepted. GitHub caps payloads at 25 MB,
// but issue and comment events are far smaller.
const MaxBody = 5 << 20

// Start runs the background worker until ctx is cancelled.
func (h *Webhook) Start(ctx context.Context) {
	h.jobs = make(chan func(context.Context), 1000)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-h.jobs:
				job(ctx)
			}
		}
	}()
}

func (h *Webhook) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

// ServeHTTP handles one delivery.
func (h *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		http.Error(w, "", http.StatusRequestEntityTooLarge)
		return
	}
	if !VerifySignature(h.Secret, r.Header.Get("X-Hub-Signature-256"), body) {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	job, err := h.parse(r.Header.Get("X-GitHub-Event"), body)
	if err != nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	if job == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	select {
	case h.jobs <- job:
		w.WriteHeader(http.StatusAccepted)
	default:
		http.Error(w, "", http.StatusServiceUnavailable)
	}
}

// VerifySignature checks GitHub's X-Hub-Signature-256 header, "sha256="
// and the hex HMAC-SHA256 of the raw body, in constant time. An empty
// secret never verifies.
func VerifySignature(secret, header string, body []byte) bool {
	hexSig, ok := strings.CutPrefix(header, "sha256=")
	if secret == "" || !ok {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

type delivery struct {
	Action     string `json:"action"`
	Repository *struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Issue   *issue `json:"issue"`
	Comment *struct {
		ID      int64  `json:"id"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		User    *user  `json:"user"`
	} `json:"comment"`
}

// parse turns a delivery into a job, or nil for a delivery the app doesn't
// act on.
func (h *Webhook) parse(event string, body []byte) (func(context.Context), error) {
	switch event {
	case "pull_request", "push", "create":
		if h.Links == nil {
			return nil, nil
		}
		return h.parseDev(event, body)
	case "issues", "issue_comment":
	default:
		return nil, nil // ping and everything else
	}
	var d delivery
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, err
	}
	if d.Repository == nil || d.Issue == nil || !validRepo(d.Repository.FullName) || d.Issue.Number <= 0 {
		return nil, nil
	}
	if d.Issue.PullRequest != nil {
		return nil, nil // pull request conversations aren't synced
	}
	key := IssueKey(d.Repository.FullName, d.Issue.Number)

	switch {
	case event == "issues":
		switch d.Action {
		case "opened", "edited", "closed", "reopened", "deleted", "transferred":
		default:
			return nil, nil
		}
		return func(ctx context.Context) {
			if err := h.Target.IssueChanged(ctx, key); err != nil && ctx.Err() == nil {
				h.logger().ErrorContext(ctx, "github: issue change failed", "issue", key, "error", err)
			}
		}, nil
	case d.Action == "created" && d.Comment != nil:
		login := ""
		if d.Comment.User != nil {
			login = d.Comment.User.Login
		}
		mine := false
		if h.Self != nil {
			self := h.Self()
			mine = self != "" && strings.EqualFold(login, self)
		}
		c := extsync.Comment{
			Key:      strconv.FormatInt(d.Comment.ID, 10),
			IssueKey: key,
			Author:   login,
			Body:     d.Comment.Body,
			URL:      d.Comment.HTMLURL,
			Mine:     mine,
		}
		return func(ctx context.Context) {
			if err := h.Target.CommentAdded(ctx, c); err != nil && ctx.Err() == nil {
				h.logger().ErrorContext(ctx, "github: comment failed", "issue", key, "error", err)
			}
		}, nil
	}
	return nil, nil
}

type devDelivery struct {
	Action     string `json:"action"`
	Repository *struct {
		FullName string `json:"full_name"`
		HTMLURL  string `json:"html_url"`
	} `json:"repository"`
	PullRequest *struct {
		Number    int       `json:"number"`
		HTMLURL   string    `json:"html_url"`
		Title     string    `json:"title"`
		Body      *string   `json:"body"`
		State     string    `json:"state"`
		Merged    bool      `json:"merged"`
		UpdatedAt time.Time `json:"updated_at"`
		Head      struct {
			Ref string `json:"ref"`
		} `json:"head"`
	} `json:"pull_request"`
	// push
	Commits []struct {
		ID        string    `json:"id"`
		Message   string    `json:"message"`
		URL       string    `json:"url"`
		Timestamp time.Time `json:"timestamp"`
		Distinct  bool      `json:"distinct"`
	} `json:"commits"`
	// create
	Ref     string `json:"ref"`
	RefType string `json:"ref_type"`
}

// maxCommits caps the commits of one push that are linked. GitHub sends at
// most 20 anyway.
const maxCommits = 20

func (h *Webhook) parseDev(event string, body []byte) (func(context.Context), error) {
	var d devDelivery
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, err
	}
	if d.Repository == nil || !validRepo(d.Repository.FullName) {
		return nil, nil
	}
	repo := d.Repository.FullName
	var run func(ctx context.Context) error
	switch event {
	case "pull_request":
		switch d.Action {
		case "opened", "edited", "closed", "reopened", "synchronize":
		default:
			return nil, nil
		}
		pr := d.PullRequest
		if pr == nil || pr.Number <= 0 {
			return nil, nil
		}
		ev := devlinks.PullRequestEvent{
			Repository: repo, Number: pr.Number, URL: pr.HTMLURL, Title: pr.Title,
			Branch: pr.Head.Ref, State: pr.State, UpdatedAt: pr.UpdatedAt,
		}
		if pr.Body != nil {
			ev.Body = *pr.Body
		}
		if pr.Merged {
			ev.State = "merged"
		}
		run = func(ctx context.Context) error { return h.Links.PullRequest(ctx, ev) }
	case "push":
		var commits []devlinks.CommitEvent
		for _, c := range d.Commits {
			if !c.Distinct || len(commits) == maxCommits {
				continue // already reported with an earlier push
			}
			commits = append(commits, devlinks.CommitEvent{Repository: repo, SHA: c.ID, URL: c.URL, Message: c.Message, Time: c.Timestamp})
		}
		if len(commits) == 0 {
			return nil, nil
		}
		run = func(ctx context.Context) error { return h.Links.Commits(ctx, commits) }
	case "create":
		if d.RefType != "branch" || d.Ref == "" {
			return nil, nil
		}
		branch, at := d.Ref, time.Now().UTC()
		segments := strings.Split(branch, "/")
		for i, seg := range segments {
			segments[i] = url.PathEscape(seg)
		}
		link := fmt.Sprintf("%s/tree/%s", d.Repository.HTMLURL, strings.Join(segments, "/"))
		run = func(ctx context.Context) error { return h.Links.BranchCreated(ctx, repo, branch, link, at) }
	}
	return func(ctx context.Context) {
		if err := run(ctx); err != nil && ctx.Err() == nil {
			h.logger().ErrorContext(ctx, "github: linking failed", "event", event, "repository", repo, "error", err)
		}
	}, nil
}
