// Package messages writes the text the app puts on items and issues, from
// the ICU MessageFormat catalogues in locales/. It implements
// extsync.Messages.
package messages

import (
	"fmt"
	"strings"

	"github.com/meadowboard/sdk-go/extsync"

	"github.com/meadowboard/app-github/internal/devlinks"
	"github.com/meadowboard/app-github/locales"
)

// Messages formats the app's messages in one language.
type Messages struct {
	msgs     map[string]string
	fallback map[string]string
}

var (
	_ extsync.Messages  = (*Messages)(nil)
	_ devlinks.Messages = (*Messages)(nil)
)

// New loads the catalogue of locale, falling back to en for missing keys and
// unknown locales. Every message must parse.
func New(locale string) (*Messages, error) {
	en, err := locales.Messages("en")
	if err != nil {
		return nil, err
	}
	m := &Messages{msgs: en, fallback: en}
	if locale != "" && locale != "en" {
		if msgs, err := locales.Messages(locale); err == nil {
			m.msgs = msgs
		}
	}
	for _, cat := range []map[string]string{m.msgs, m.fallback} {
		for k, msg := range cat {
			if _, err := format(msg, nil, false); err != nil {
				return nil, fmt.Errorf("messages: %s: %w", k, err)
			}
		}
	}
	return m, nil
}

// Format returns the message for key with its arguments filled in. It
// supports simple ICU arguments ({name}); argument values are inserted as
// they are and never parsed.
func (m *Messages) Format(key string, args map[string]string) string {
	for _, cat := range []map[string]string{m.msgs, m.fallback} {
		if msg, ok := cat[key]; ok {
			if out, err := format(msg, args, true); err == nil {
				return out
			}
		}
	}
	return key
}

func format(msg string, args map[string]string, fill bool) (string, error) {
	var b strings.Builder
	for i := 0; i < len(msg); i++ {
		switch msg[i] {
		case '{':
			end := strings.IndexByte(msg[i:], '}')
			if end < 0 {
				return "", fmt.Errorf("unbalanced { at %d", i)
			}
			name := strings.TrimSpace(msg[i+1 : i+end])
			if name == "" || strings.ContainsAny(name, "{,") {
				return "", fmt.Errorf("only simple arguments are supported, got {%s}", name)
			}
			if fill {
				v, ok := args[name]
				if !ok {
					return "", fmt.Errorf("no value for %q", name)
				}
				b.WriteString(v)
			}
			i += end
		case '}':
			return "", fmt.Errorf("unbalanced } at %d", i)
		default:
			b.WriteByte(msg[i])
		}
	}
	return b.String(), nil
}

// CommentToTracker implements extsync.Messages.
func (m *Messages) CommentToTracker(author, body string) string {
	if author == "" {
		return m.Format("comment.to_github_unknown", map[string]string{"body": body})
	}
	return m.Format("comment.to_github", map[string]string{"author": author, "body": body})
}

// CommentFromTracker implements extsync.Messages.
func (m *Messages) CommentFromTracker(c extsync.Comment) string {
	return m.Format("comment.from_github", map[string]string{"author": c.Author, "url": c.URL, "body": c.Body})
}

// Rationale implements extsync.Messages.
func (m *Messages) Rationale(is *extsync.Issue) string {
	return m.Format("proposal.rationale", map[string]string{"issue": is.Key, "url": is.URL})
}

// MergedRationale implements devlinks.Messages.
func (m *Messages) MergedRationale(pr devlinks.Link) string {
	return m.Format("proposal.merged_rationale", map[string]string{"title": pr.Title, "url": pr.URL})
}
