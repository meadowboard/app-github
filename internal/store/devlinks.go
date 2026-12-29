package store

import (
	"context"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/devlinks"
)

var _ devlinks.PullRequestStore = (*Store)(nil)

// PutDevLink implements devlinks.Store.
func (s *Store) PutDevLink(ctx context.Context, l devlinks.Link) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO dev_links (item_id, kind, repository, ref, url, title, state, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (item_id, kind, repository, ref) DO UPDATE SET
			url = EXCLUDED.url, title = EXCLUDED.title, state = EXCLUDED.state, updated_at = EXCLUDED.updated_at`,
		l.ItemID, string(l.Kind), l.Repository, l.Ref, l.URL, l.Title, l.State, l.UpdatedAt)
	return err
}

// DevLinks implements devlinks.Store: an item's links, newest first.
func (s *Store) DevLinks(ctx context.Context, itemID uuid.UUID) ([]devlinks.Link, error) {
	return s.devLinks(ctx, "item_id = $1", itemID)
}

// PullRequestLinks implements devlinks.PullRequestStore.
func (s *Store) PullRequestLinks(ctx context.Context, repository, number string) ([]devlinks.Link, error) {
	return s.devLinks(ctx, "kind = 'pull_request' AND repository = $1 AND ref = $2", repository, number)
}

func (s *Store) devLinks(ctx context.Context, where string, args ...any) ([]devlinks.Link, error) {
	rows, err := s.pool.Query(ctx, `SELECT item_id, kind, repository, ref, url, title, state, updated_at
		FROM dev_links WHERE `+where+` ORDER BY updated_at DESC, kind, repository, ref`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []devlinks.Link
	for rows.Next() {
		var (
			l    devlinks.Link
			kind string
		)
		if err := rows.Scan(&l.ItemID, &kind, &l.Repository, &l.Ref, &l.URL, &l.Title, &l.State, &l.UpdatedAt); err != nil {
			return nil, err
		}
		l.Kind = devlinks.Kind(kind)
		l.UpdatedAt = l.UpdatedAt.UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}
