// Package github is the GitHub side of the app: a REST client that
// implements extsync.Tracker for GitHub issues, and the webhook receiver.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/meadowboard/sdk-go/devlinks"
	"github.com/meadowboard/sdk-go/extsync"
)

// DefaultBaseURL is GitHub's REST API.
const DefaultBaseURL = "https://api.github.com"

// Client calls the GitHub REST API with a token. It implements
// extsync.Tracker; issue keys look like "owner/repo#12" and containers like
// "owner/repo".
type Client struct {
	// BaseURL defaults to DefaultBaseURL. GitHub Enterprise Server uses
	// https://<host>/api/v3.
	BaseURL string
	// Token is a token that may read and write the repositories' issues.
	Token string
	// HTTPClient defaults to a client with a 30 second timeout.
	HTTPClient *http.Client
	// UserAgent identifies the app to GitHub.
	UserAgent string
	// Now defaults to time.Now. It is used to turn rate limit resets into
	// waits.
	Now func() time.Time
}

var _ extsync.Tracker = (*Client)(nil)

// IssueKey is the key of issue number n in owner/repo.
func IssueKey(repo string, n int) string { return repo + "#" + strconv.Itoa(n) }

// ParseIssueKey splits "owner/repo#12".
func ParseIssueKey(key string) (repo string, n int, err error) {
	repo, num, ok := strings.Cut(key, "#")
	if ok {
		n, err = strconv.Atoi(num)
	}
	if !ok || err != nil || n <= 0 || !validRepo(repo) {
		return "", 0, fmt.Errorf("github: invalid issue key %q", key)
	}
	return repo, n, nil
}

func validRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && validName(owner) && validName(name)
}

func validName(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 100 {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.'
	}) < 0
}

// issue is the part of GitHub's issue resource the app uses.
type issue struct {
	Number      int       `json:"number"`
	HTMLURL     string    `json:"html_url"`
	Title       string    `json:"title"`
	Body        *string   `json:"body"`
	State       string    `json:"state"`
	StateReason *string   `json:"state_reason"`
	UpdatedAt   time.Time `json:"updated_at"`
	PullRequest *struct{} `json:"pull_request"`
	User        *user     `json:"user"`
	// RepositoryURL ends in /repos/<owner>/<repo>.
	RepositoryURL string `json:"repository_url"`
}

type user struct {
	Login string `json:"login"`
}

func (is *issue) toIssue(repo string) *extsync.Issue {
	out := &extsync.Issue{
		Key:       IssueKey(repo, is.Number),
		Container: repo,
		URL:       is.HTMLURL,
		State: extsync.State{
			Title:  is.Title,
			Closed: is.State == "closed",
		},
		UpdatedAt: is.UpdatedAt,
	}
	if is.Body != nil {
		out.Body = *is.Body
	}
	out.NotPlanned = out.Closed && is.StateReason != nil && *is.StateReason == "not_planned"
	return out
}

// issueRequest is the body of creating or updating an issue.
type issueRequest struct {
	Title       string  `json:"title"`
	Body        string  `json:"body"`
	State       string  `json:"state,omitempty"`
	StateReason *string `json:"state_reason,omitempty"`
}

func requestFor(s extsync.State, withState bool) issueRequest {
	r := issueRequest{Title: s.Title, Body: s.Body}
	if !withState {
		return r
	}
	if !s.Closed {
		r.State = "open"
		return r
	}
	r.State = "closed"
	reason := "completed"
	if s.NotPlanned {
		reason = "not_planned"
	}
	r.StateReason = &reason
	return r
}

// Issue reads an issue. Pull requests are reported as not found: only
// issues are synced.
func (c *Client) Issue(ctx context.Context, key string) (*extsync.Issue, error) {
	repo, n, err := ParseIssueKey(key)
	if err != nil {
		return nil, err
	}
	var is issue
	if err := c.do(ctx, http.MethodGet, repoPath(repo, "issues", strconv.Itoa(n)), nil, &is); err != nil {
		return nil, err
	}
	if is.PullRequest != nil {
		return nil, extsync.ErrIssueNotFound
	}
	return is.toIssue(repo), nil
}

// IssueRepository returns the repository an issue is in now. It differs from
// the key's when the issue was transferred or the repository renamed.
func (c *Client) IssueRepository(ctx context.Context, key string) (string, error) {
	repo, n, err := ParseIssueKey(key)
	if err != nil {
		return "", err
	}
	var is issue
	if err := c.do(ctx, http.MethodGet, repoPath(repo, "issues", strconv.Itoa(n)), nil, &is); err != nil {
		return "", err
	}
	_, in, ok := strings.Cut(is.RepositoryURL, "/repos/")
	if !ok || !validRepo(in) {
		return "", fmt.Errorf("github: issue %s has no repository", key)
	}
	return in, nil
}

// PullRequest reads a pull request. It returns extsync.ErrIssueNotFound when
// there is none.
func (c *Client) PullRequest(ctx context.Context, repo string, n int) (*devlinks.PullRequestEvent, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("github: invalid repository %q", repo)
	}
	var pr struct {
		Number    int       `json:"number"`
		HTMLURL   string    `json:"html_url"`
		Title     string    `json:"title"`
		Body      string    `json:"body"`
		State     string    `json:"state"`
		Merged    bool      `json:"merged"`
		UpdatedAt time.Time `json:"updated_at"`
		Head      struct {
			Ref string `json:"ref"`
		} `json:"head"`
		Base struct {
			Repo struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"base"`
	}
	if err := c.do(ctx, http.MethodGet, repoPath(repo, "pulls", strconv.Itoa(n)), nil, &pr); err != nil {
		return nil, err
	}
	out := &devlinks.PullRequestEvent{
		Repository: pr.Base.Repo.FullName,
		Number:     pr.Number,
		URL:        pr.HTMLURL,
		Title:      pr.Title,
		Body:       pr.Body,
		Branch:     pr.Head.Ref,
		State:      pr.State,
		UpdatedAt:  pr.UpdatedAt,
	}
	if pr.Merged {
		out.State = "merged"
	}
	return out, nil
}

// CreateIssue creates an issue in repo, closed if s is closed.
func (c *Client) CreateIssue(ctx context.Context, repo string, s extsync.State) (*extsync.Issue, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("github: invalid repository %q", repo)
	}
	var is issue
	if err := c.do(ctx, http.MethodPost, repoPath(repo, "issues"), requestFor(s, false), &is); err != nil {
		return nil, err
	}
	if !s.Closed {
		return is.toIssue(repo), nil
	}
	// Issues are created open; close it in a second step.
	return c.UpdateIssue(ctx, IssueKey(repo, is.Number), s)
}

// UpdateIssue sets an issue's title, body and state.
func (c *Client) UpdateIssue(ctx context.Context, key string, s extsync.State) (*extsync.Issue, error) {
	repo, n, err := ParseIssueKey(key)
	if err != nil {
		return nil, err
	}
	var is issue
	if err := c.do(ctx, http.MethodPatch, repoPath(repo, "issues", strconv.Itoa(n)), requestFor(s, true), &is); err != nil {
		return nil, err
	}
	return is.toIssue(repo), nil
}

// AddComment comments on an issue and returns the comment's id.
func (c *Client) AddComment(ctx context.Context, key, body string) (string, error) {
	repo, n, err := ParseIssueKey(key)
	if err != nil {
		return "", err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := c.do(ctx, http.MethodPost, repoPath(repo, "issues", strconv.Itoa(n), "comments"), map[string]string{"body": body}, &out); err != nil {
		return "", err
	}
	return strconv.FormatInt(out.ID, 10), nil
}

// Login returns the login of the token's user, so the app can recognise its
// own writes in webhooks.
func (c *Client) Login(ctx context.Context) (string, error) {
	var u user
	if err := c.do(ctx, http.MethodGet, "/user", nil, &u); err != nil {
		return "", err
	}
	return u.Login, nil
}

func repoPath(repo string, parts ...string) string {
	owner, name, _ := strings.Cut(repo, "/")
	p := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
	for _, part := range parts {
		p += "/" + url.PathEscape(part)
	}
	return p
}

// Error is an error response from GitHub.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("github: %d %s", e.Status, e.Message)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return extsync.Temporary(err, 0)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return extsync.Temporary(err, 0)
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		if out == nil {
			return nil
		}
		return json.Unmarshal(data, out)
	}
	var msg struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &msg)
	e := &Error{Status: res.StatusCode, Message: msg.Message}
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return fmt.Errorf("%w: %w", extsync.ErrIssueNotFound, e)
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 || rateLimited(res):
		return extsync.Temporary(e, c.retryAfter(res))
	}
	return e
}

// rateLimited reports a 403 that GitHub uses for primary and secondary rate
// limits.
func rateLimited(res *http.Response) bool {
	return res.StatusCode == http.StatusForbidden &&
		(res.Header.Get("Retry-After") != "" || res.Header.Get("X-RateLimit-Remaining") == "0")
}

func (c *Client) retryAfter(res *http.Response) time.Duration {
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if res.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			now := time.Now
			if c.Now != nil {
				now = c.Now
			}
			if d := time.Unix(reset, 0).Sub(now()); d > 0 {
				return d
			}
		}
	}
	return 0
}

// UpdatedIssues returns the keys of the issues in repo updated at or after
// since, oldest first, without pull requests. It reads at most maxPages
// pages of 100.
func (c *Client) UpdatedIssues(ctx context.Context, repo string, since time.Time, maxPages int) ([]string, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("github: invalid repository %q", repo)
	}
	var keys []string
	for page := 1; page <= maxPages; page++ {
		q := url.Values{
			"state":     {"all"},
			"sort":      {"updated"},
			"direction": {"asc"},
			"since":     {since.UTC().Format(time.RFC3339)},
			"per_page":  {"100"},
			"page":      {strconv.Itoa(page)},
		}
		var issues []issue
		if err := c.do(ctx, http.MethodGet, repoPath(repo, "issues")+"?"+q.Encode(), nil, &issues); err != nil {
			return nil, err
		}
		for _, is := range issues {
			if is.PullRequest == nil {
				keys = append(keys, IssueKey(repo, is.Number))
			}
		}
		if len(issues) < 100 {
			break
		}
	}
	return keys, nil
}
