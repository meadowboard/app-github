package devlinks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/meadowboard"
	"github.com/meadowboard/sdk-go/meadowboard/gen"
	"github.com/meadowboard/sdk-go/mutations"
)

// Kind is what kind of thing names an item.
type Kind string

const (
	PullRequest Kind = "pull_request"
	Branch      Kind = "branch"
	Commit      Kind = "commit"
)

// Link is a pull request, branch or commit that names an item.
type Link struct {
	ItemID     uuid.UUID
	Kind       Kind
	Repository string
	// Ref is the pull request number, the branch name or the commit SHA.
	Ref   string
	URL   string
	Title string
	// State is open, merged or closed for pull requests, and empty
	// otherwise.
	State     string
	UpdatedAt time.Time
}

// Store keeps links.
type Store interface {
	PutDevLink(ctx context.Context, l Link) error
	DevLinks(ctx context.Context, itemID uuid.UUID) ([]Link, error)
}

// Messages writes the text the Linker puts on proposals.
type Messages interface {
	// MergedRationale says that a merged pull request closes the item.
	MergedRationale(pr Link) string
}

// PullRequestEvent is a pull request as GitHub reported it.
type PullRequestEvent struct {
	Repository string
	Number     int
	URL        string
	Title      string
	Body       string
	Branch     string
	// State is open, merged or closed.
	State     string
	UpdatedAt time.Time
}

// CommitEvent is a pushed commit.
type CommitEvent struct {
	Repository string
	SHA        string
	URL        string
	Message    string
	Time       time.Time
}

// Linker records which pull requests, branches and commits name which
// items, and proposes moving an item to done when a pull request that says
// it closes the item is merged.
type Linker struct {
	Client   *meadowboard.Client
	Store    Store
	Messages Messages
	Logger   *slog.Logger
	// NewID defaults to uuid.NewV7.
	NewID func() (uuid.UUID, error)

	mu   sync.Mutex
	refs map[string]*gen.Item // nil value: the reference names no item the app can see
}

// PullRequest records a pull request event.
func (l *Linker) PullRequest(ctx context.Context, pr PullRequestEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	link := Link{
		Kind:       PullRequest,
		Repository: pr.Repository,
		Ref:        fmt.Sprint(pr.Number),
		URL:        pr.URL,
		Title:      pr.Title,
		State:      pr.State,
		UpdatedAt:  pr.UpdatedAt,
	}
	refs := Refs(pr.Title + "\n" + pr.Branch + "\n" + pr.Body)
	closing := ClosingRefs(pr.Title + "\n" + pr.Body)
	for _, ref := range refs {
		item, err := l.item(ctx, ref)
		if err != nil {
			return err
		}
		if item == nil {
			continue
		}
		link.ItemID = item.Id
		if err := l.Store.PutDevLink(ctx, link); err != nil {
			return err
		}
		if pr.State == "merged" && slices.Contains(closing, ref) {
			if err := l.proposeDone(ctx, item, link); err != nil {
				return err
			}
		}
	}
	return nil
}

// BranchCreated records a new branch.
func (l *Linker) BranchCreated(ctx context.Context, repo, branch, url string, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.put(ctx, Refs(branch), Link{Kind: Branch, Repository: repo, Ref: branch, URL: url, Title: branch, UpdatedAt: at})
}

// Commits records pushed commits.
func (l *Linker) Commits(ctx context.Context, commits []CommitEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range commits {
		title, _, _ := cut(c.Message)
		err := l.put(ctx, Refs(c.Message), Link{Kind: Commit, Repository: c.Repository, Ref: c.SHA, URL: c.URL, Title: title, UpdatedAt: c.Time})
		if err != nil {
			return err
		}
	}
	return nil
}

func cut(msg string) (string, string, bool) {
	for i := 0; i < len(msg); i++ {
		if msg[i] == '\n' {
			return msg[:i], msg[i+1:], true
		}
	}
	return msg, "", false
}

func (l *Linker) put(ctx context.Context, refs []string, link Link) error {
	for _, ref := range refs {
		item, err := l.item(ctx, ref)
		if err != nil {
			return err
		}
		if item == nil {
			continue
		}
		link.ItemID = item.Id
		if err := l.Store.PutDevLink(ctx, link); err != nil {
			return err
		}
	}
	return nil
}

// item resolves a reference. It caches what it finds for the life of the
// Linker, since a reference keeps naming the same item.
func (l *Linker) item(ctx context.Context, ref string) (*gen.Item, error) {
	if l.refs == nil {
		l.refs = map[string]*gen.Item{}
	}
	if it, ok := l.refs[ref]; ok && it == nil {
		return nil, nil
	}
	res, err := l.Client.GetItemByRefWithResponse(ctx, ref)
	if err == nil {
		err = meadowboard.CheckResponse(res.HTTPResponse, res.Body)
	}
	var p *meadowboard.Problem
	if errors.As(err, &p) && p.Status == 404 {
		l.refs[ref] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("devlinks: resolve %s: %w", ref, err)
	}
	// Only the miss is cached: the item's status changes.
	return &res.JSON200.Item, nil
}

func (l *Linker) proposeDone(ctx context.Context, item *gen.Item, pr Link) error {
	res, err := l.Client.GetProjectWithResponse(ctx, item.ProjectId)
	if err == nil {
		err = meadowboard.CheckResponse(res.HTTPResponse, res.Body)
	}
	if err != nil {
		return fmt.Errorf("devlinks: read project %s: %w", item.ProjectId, err)
	}
	statuses := slices.Clone(res.JSON200.Statuses)
	slices.SortStableFunc(statuses, func(a, b gen.Status) int { return a.Position - b.Position })
	var done uuid.UUID
	for _, st := range statuses {
		if st.Id == item.StatusId && (st.Category == gen.StatusCategoryDone || st.Category == gen.StatusCategoryCancelled) {
			return nil // already closed
		}
		if done == uuid.Nil && st.Category == gen.StatusCategoryDone {
			done = st.Id
		}
	}
	if done == uuid.Nil {
		return nil
	}
	newID := l.NewID
	if newID == nil {
		newID = uuid.NewV7
	}
	id, err := newID()
	if err != nil {
		return err
	}
	merged := gen.EvidencePullRequestsState("merged")
	title := pr.Title
	evidence := gen.Evidence{PullRequests: &[]struct {
		State *gen.EvidencePullRequestsState `json:"state,omitempty"`
		Title *string                        `json:"title,omitempty"`
		Url   string                         `json:"url"`
	}{{State: &merged, Title: &title, Url: pr.URL}}}
	version := item.Version
	r, err := (&mutations.Submitter{Client: l.Client}).Propose(ctx, mutations.Proposal{
		ID:              id,
		Name:            mutations.NameSetStatus,
		Args:            gen.SetStatusArgs{ItemId: item.Id, StatusId: done},
		Rationale:       l.Messages.MergedRationale(pr),
		BaseItemVersion: &version,
	}, mutations.WithEvidence(evidence))
	if err != nil {
		return fmt.Errorf("devlinks: propose done: %w", err)
	}
	if r.Status != mutations.Proposed && r.Status != mutations.Applied {
		l.logger().WarnContext(ctx, "devlinks: proposal not made", "item", item.Id, "status", r.Status)
	}
	return nil
}

func (l *Linker) logger() *slog.Logger {
	if l.Logger != nil {
		return l.Logger
	}
	return slog.Default()
}
