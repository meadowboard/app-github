package store

import (
	"context"

	"github.com/google/uuid"

	"github.com/meadowboard/app-github/internal/devlinks"
)

var _ devlinks.Store = (*Store)(nil)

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
	rows, err := s.pool.Query(ctx, `SELECT item_id, kind, repository, ref, url, title, state, updated_at
		FROM dev_links WHERE item_id = $1 ORDER BY updated_at DESC, kind, repository, ref`, itemID)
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
