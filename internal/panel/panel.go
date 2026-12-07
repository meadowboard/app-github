// Package panel renders the app's declarative side panel on items: the
// linked GitHub issue and the pull requests, branches and commits that name
// the item (specs/app-manifest.md, Declarative UI).
package panel

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/extsync"
	"github.com/meadowboard/sdk-go/webhooks"

	"github.com/meadowboard/app-github/internal/devlinks"
	"github.com/meadowboard/app-github/internal/messages"
)

// Node is an AppUiNode.
type Node struct {
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	Label    string `json:"label,omitempty"`
	Value    string `json:"value,omitempty"`
	Text     string `json:"text,omitempty"`
	Href     string `json:"href,omitempty"`
	Children []Node `json:"children,omitempty"`
}

// perKind caps the links of each kind shown, so a tree stays well within
// the host's limit of 200 nodes.
const perKind = 20

// Links reads what the panel shows.
type Links interface {
	LinkByItem(ctx context.Context, itemID uuid.UUID) (*extsync.Link, error)
	DevLinks(ctx context.Context, itemID uuid.UUID) ([]devlinks.Link, error)
}

// Handler serves the side panel. Meadowboard signs each request with the
// app's signing secret, like a webhook.
type Handler struct {
	Verifier *webhooks.Verifier
	Links    Links
	// Messages returns the messages of a locale.
	Messages func(locale string) *messages.Messages
	Logger   *slog.Logger
}

type request struct {
	Context struct {
		Slot   string    `json:"slot"`
		ItemID uuid.UUID `json:"item_id"`
		Locale string    `json:"locale"`
	} `json:"context"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "", http.StatusRequestEntityTooLarge)
		return
	}
	if _, err := h.Verifier.Verify(r.Header, body); err != nil {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil || req.Context.Slot != "item_side_panel" || req.Context.ItemID == uuid.Nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	tree, err := h.Render(r.Context(), req.Context.ItemID, h.Messages(req.Context.Locale))
	if err != nil {
		if h.Logger != nil {
			h.Logger.ErrorContext(r.Context(), "panel: render failed", "item", req.Context.ItemID, "error", err)
		}
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tree)
}

// Render builds the panel of an item.
func (h *Handler) Render(ctx context.Context, itemID uuid.UUID, m *messages.Messages) (Node, error) {
	root := Node{Type: "card", Title: m.Format("panel.title", nil)}
	issue, err := h.Links.LinkByItem(ctx, itemID)
	if err != nil {
		return Node{}, err
	}
	if issue != nil && issue.State == extsync.Linked && issue.IssueURL != "" {
		root.Children = append(root.Children, Node{
			Type: "link", Label: m.Format("panel.issue", map[string]string{"issue": issue.IssueKey}), Href: issue.IssueURL,
		})
	}
	links, err := h.Links.DevLinks(ctx, itemID)
	if err != nil {
		return Node{}, err
	}
	sections := []struct {
		kind  devlinks.Kind
		title string
	}{
		{devlinks.PullRequest, "panel.pull_requests"},
		{devlinks.Branch, "panel.branches"},
		{devlinks.Commit, "panel.commits"},
	}
	for _, sec := range sections {
		list := Node{Type: "list"}
		for _, l := range links {
			if l.Kind != sec.kind || len(list.Children) == perKind {
				continue
			}
			list.Children = append(list.Children, Node{Type: "link", Label: label(m, l), Href: l.URL})
		}
		if len(list.Children) == 0 {
			continue
		}
		root.Children = append(root.Children, Node{Type: "divider"}, Node{Type: "text", Text: m.Format(sec.title, nil)}, list)
	}
	if len(root.Children) == 0 {
		root.Children = []Node{{Type: "text", Text: m.Format("panel.empty", nil)}}
	}
	return root, nil
}

func label(m *messages.Messages, l devlinks.Link) string {
	switch l.Kind {
	case devlinks.PullRequest:
		key := "panel.pull_request_closed"
		switch l.State {
		case "open":
			key = "panel.pull_request_open"
		case "merged":
			key = "panel.pull_request_merged"
		}
		return truncate(m.Format(key, map[string]string{"number": l.Ref, "title": l.Title}))
	case devlinks.Commit:
		sha := l.Ref
		if len(sha) > 7 {
			sha = sha[:7]
		}
		return truncate(m.Format("panel.commit", map[string]string{"sha": sha, "title": l.Title}))
	}
	return truncate(l.Ref)
}

// truncate keeps a label within AppUiNode's 200 characters.
func truncate(s string) string {
	r := []rune(s)
	if len(r) <= 200 {
		return s
	}
	return string(r[:199]) + "…"
}
