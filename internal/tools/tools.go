// Package tools answers the app's MCP tools: agents see what is linked to an
// item on GitHub, and link an issue or a pull request that already exists.
// Every call acts for its caller (act_for_caller in the manifest), so the
// caller's own access decides which items it may name.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/apptools"
	"github.com/meadowboard/sdk-go/devlinks"
	"github.com/meadowboard/sdk-go/extsync"
	"github.com/meadowboard/sdk-go/meadowboard"

	"github.com/meadowboard/app-github/internal/github"
	"github.com/meadowboard/app-github/internal/manifest"
	"github.com/meadowboard/app-github/internal/messages"
)

// maxLinks caps the pull requests, branches and commits of an answer. The
// newest come first.
const maxLinks = 50

// Links reads what is linked to an item.
type Links interface {
	LinkByItem(ctx context.Context, itemID uuid.UUID) (*extsync.Link, error)
	DevLinks(ctx context.Context, itemID uuid.UUID) ([]devlinks.Link, error)
}

// Linker links issues. *extsync.Syncer implements it.
type Linker interface {
	RequestLink(ctx context.Context, req extsync.LinkRequest) (*extsync.LinkResult, error)
}

// PullRequestLinker links pull requests. *devlinks.Linker implements it.
type PullRequestLinker interface {
	LinkPullRequest(ctx context.Context, itemID uuid.UUID, pr devlinks.PullRequestEvent) error
}

// GitHub reads what a tool links.
type GitHub interface {
	IssueRepository(ctx context.Context, key string) (string, error)
	PullRequest(ctx context.Context, repo string, n int) (*devlinks.PullRequestEvent, error)
}

// Tools are the app's tools.
type Tools struct {
	Links        Links
	Issues       Linker
	PullRequests PullRequestLinker
	GitHub       GitHub
	Routes       []extsync.Route
	Messages     *messages.Messages
}

// All returns the tools by their name in the manifest.
func (t *Tools) All() map[string]apptools.Tool {
	return map[string]apptools.Tool{
		manifest.ToolGetLinks:        t.getLinks,
		manifest.ToolLinkIssue:       t.linkIssue,
		manifest.ToolLinkPullRequest: t.linkPullRequest,
	}
}

// Issue is a linked issue in an answer.
type Issue struct {
	Key   string `json:"key"`
	URL   string `json:"url"`
	State string `json:"state,omitempty"`
}

// DevLink is a linked pull request, branch or commit in an answer.
type DevLink struct {
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Title      string `json:"title"`
	State      string `json:"state,omitempty"`
	URL        string `json:"url"`
}

func (t *Tools) getLinks(ctx context.Context, c *apptools.Call) (*apptools.Result, error) {
	var args struct {
		ItemID uuid.UUID `json:"item_id"`
	}
	if err := c.Decode(&args); err != nil {
		return nil, err
	}
	if _, _, err := t.item(ctx, c, args.ItemID); err != nil {
		return nil, err
	}
	out := struct {
		Issue *Issue    `json:"issue"`
		Links []DevLink `json:"links"`
	}{Links: []DevLink{}}
	link, err := t.Links.LinkByItem(ctx, args.ItemID)
	if err != nil {
		return nil, err
	}
	if link != nil && (link.State == extsync.Linked || link.State == extsync.Pending) {
		out.Issue = &Issue{Key: link.IssueKey, URL: link.IssueURL, State: string(link.State)}
	}
	links, err := t.Links.DevLinks(ctx, args.ItemID)
	if err != nil {
		return nil, err
	}
	for _, l := range links[:min(len(links), maxLinks)] {
		out.Links = append(out.Links, DevLink{Kind: string(l.Kind), Repository: l.Repository, Ref: l.Ref, Title: l.Title, State: l.State, URL: l.URL})
	}
	text, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return &apptools.Result{Text: string(text), Structured: out}, nil
}

func (t *Tools) linkIssue(ctx context.Context, c *apptools.Call) (*apptools.Result, error) {
	var args struct {
		ItemID uuid.UUID `json:"item_id"`
		Issue  string    `json:"issue"`
	}
	if err := c.Decode(&args); err != nil {
		return nil, err
	}
	client, project, err := t.item(ctx, c, args.ItemID)
	if err != nil {
		return nil, err
	}
	repo, n, err := t.target(project, args.Issue)
	if err != nil {
		return nil, err
	}
	key := github.IssueKey(repo, n)
	// GitHub answers for an issue that was transferred with the issue in its
	// new repository, which may be one this project has nothing to do with.
	in, err := t.GitHub.IssueRepository(ctx, key)
	if err != nil {
		return nil, t.explain(err, "tools.error.issue_not_found", "github.issue_not_found")
	}
	if !strings.EqualFold(in, repo) {
		return nil, t.refuse("tools.error.issue_not_found", "github.issue_not_found")
	}
	res, err := t.Issues.RequestLink(ctx, extsync.LinkRequest{Client: client, ItemID: args.ItemID, Container: repo, IssueKey: key})
	switch {
	case errors.Is(err, extsync.ErrItemNotFound):
		return nil, t.refuse("tools.error.item_not_found", "item.not_found")
	case errors.Is(err, extsync.ErrNotRouted):
		return nil, t.refuse("tools.error.not_connected", "github.repository_not_connected")
	case errors.Is(err, extsync.ErrIssueLinked):
		return nil, t.refuse("tools.error.issue_linked", "github.issue_linked")
	case errors.Is(err, extsync.ErrItemLinked):
		return nil, t.refuse("tools.error.item_linked", "github.item_linked")
	case err != nil:
		return nil, t.explain(err, "tools.error.issue_not_found", "github.issue_not_found")
	}
	out := struct {
		Status     string     `json:"status"`
		ProposalID *uuid.UUID `json:"proposal_id,omitempty"`
		Issue      Issue      `json:"issue"`
	}{Status: "applied", Issue: Issue{Key: res.Issue.Key, URL: res.Issue.URL, State: string(res.State)}}
	text := "tools.link_issue.linked"
	if res.State == extsync.Pending {
		text = "tools.link_issue.proposed"
		out.Status = "proposed"
		if res.ProposalID != uuid.Nil {
			out.ProposalID = &res.ProposalID
		}
	}
	return &apptools.Result{Text: t.Messages.Format(text, map[string]string{"issue": res.Issue.Key}), Structured: out}, nil
}

func (t *Tools) linkPullRequest(ctx context.Context, c *apptools.Call) (*apptools.Result, error) {
	var args struct {
		ItemID      uuid.UUID `json:"item_id"`
		PullRequest string    `json:"pull_request"`
	}
	if err := c.Decode(&args); err != nil {
		return nil, err
	}
	_, project, err := t.item(ctx, c, args.ItemID)
	if err != nil {
		return nil, err
	}
	repo, n, err := t.target(project, args.PullRequest)
	if err != nil {
		return nil, err
	}
	pr, err := t.GitHub.PullRequest(ctx, repo, n)
	if err != nil {
		return nil, t.explain(err, "tools.error.pull_request_not_found", "github.pull_request_not_found")
	}
	if !strings.EqualFold(pr.Repository, repo) {
		return nil, t.refuse("tools.error.pull_request_not_found", "github.pull_request_not_found")
	}
	if err := t.PullRequests.LinkPullRequest(ctx, args.ItemID, *pr); err != nil {
		return nil, err
	}
	key := github.IssueKey(pr.Repository, pr.Number)
	return &apptools.Result{
		Text: t.Messages.Format("tools.link_pull_request.linked", map[string]string{"pull_request": key}),
		Structured: struct {
			PullRequest Issue `json:"pull_request"`
		}{Issue{Key: key, URL: pr.URL, State: pr.State}},
	}, nil
}

// item checks that the caller sees an item, and returns the call's client
// and the item's project.
func (t *Tools) item(ctx context.Context, c *apptools.Call, id uuid.UUID) (*meadowboard.Client, uuid.UUID, error) {
	client, err := c.Client()
	if err != nil {
		return nil, uuid.Nil, err
	}
	res, err := client.GetItemWithResponse(ctx, id)
	if err == nil {
		err = meadowboard.CheckResponse(res.HTTPResponse, res.Body)
	}
	var p *meadowboard.Problem
	if errors.As(err, &p) && p.Status == 404 {
		return nil, uuid.Nil, t.refuse("tools.error.item_not_found", "item.not_found")
	}
	if err != nil {
		return nil, uuid.Nil, err
	}
	return client, res.JSON200.Item.ProjectId, nil
}

// target reads "owner/repo#12" and checks that the repository is the one
// connected with the project, so nobody reaches another repository with the
// app's GitHub token.
func (t *Tools) target(project uuid.UUID, ref string) (string, int, error) {
	repo, n, err := github.ParseIssueKey(strings.TrimSpace(ref))
	if err != nil {
		return "", 0, t.refuse("tools.error.reference", "github.reference_invalid")
	}
	for _, r := range t.Routes {
		if r.ProjectID == project && strings.EqualFold(r.Container, repo) {
			return r.Container, n, nil
		}
	}
	return "", 0, t.refuse("tools.error.not_connected", "github.repository_not_connected")
}

// explain tells the caller that something isn't on GitHub, or that GitHub
// didn't answer.
func (t *Tools) explain(err error, notFound, reason string) error {
	var (
		temp *extsync.TemporaryError
		gh   *github.Error
	)
	switch {
	case errors.Is(err, extsync.ErrIssueNotFound):
		return t.refuse(notFound, reason)
	case errors.As(err, &temp):
		return t.refuse("tools.error.unavailable", "github.unavailable")
	case errors.As(err, &gh) && (gh.Status == http.StatusUnauthorized || gh.Status == http.StatusForbidden):
		return t.refuse("tools.error.forbidden", "github.forbidden")
	}
	return err
}

func (t *Tools) refuse(key, reason string) error {
	return &apptools.Error{Message: t.Messages.Format(key, nil), ReasonKey: reason}
}
