// Package store keeps the app's own state in PostgreSQL: links between items
// and issues, comments already copied, and the event feed cursor. It
// implements extsync.Store.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/meadowboard/sdk-go/extsync"
)

//go:embed migrations/*.sql
var migrations embed.FS

// MinPostgresMajor is the oldest supported PostgreSQL major version.
const MinPostgresMajor = 16

// Store is the PostgreSQL store.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

var _ extsync.Store = (*Store)(nil)

// Open connects to the database at dsn and applies pending migrations.
func Open(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	s := &Store{pool: pool, now: time.Now}
	if err := s.checkVersion(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the connections.
func (s *Store) Close() { s.pool.Close() }

func (s *Store) checkVersion(ctx context.Context) error {
	var num int
	if err := s.pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		return fmt.Errorf("store: read the server version: %w", err)
	}
	if num/10000 < MinPostgresMajor {
		return fmt.Errorf("store: PostgreSQL %d or newer is required, the server is %d", MinPostgresMajor, num/10000)
	}
	return nil
}

// migrate applies the embedded migrations that haven't been applied yet,
// each in its own transaction. An advisory lock keeps two instances from
// migrating at once.
func (s *Store) migrate(ctx context.Context) error {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	const lock = 0x6d625f676831 // "mb_gh1"
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lock); err != nil {
		return fmt.Errorf("store: lock for migrations: %w", err)
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lock) }()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL)`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}
	for _, name := range names {
		version := strings.TrimSuffix(strings.TrimPrefix(name, "migrations/"), ".sql")
		var done bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", version).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sql, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES ($1, $2)", version, s.now())
			return err
		})
		if err != nil {
			return fmt.Errorf("store: migration %s: %w", version, err)
		}
	}
	return nil
}

const linkColumns = "item_id, project_id, issue_key, issue_url, state, synced, proposed"

// state is extsync.State as stored.
type state struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	Closed     bool   `json:"closed"`
	NotPlanned bool   `json:"not_planned"`
}

func fromState(s extsync.State) state {
	return state{Title: s.Title, Body: s.Body, Closed: s.Closed, NotPlanned: s.NotPlanned}
}

func (s state) toState() extsync.State {
	return extsync.State{Title: s.Title, Body: s.Body, Closed: s.Closed, NotPlanned: s.NotPlanned}
}

func (s *Store) links(ctx context.Context, where string, arg any) ([]*extsync.Link, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+linkColumns+" FROM links WHERE "+where+" ORDER BY item_id", arg)
	if err != nil {
		return nil, err
	}
	var out []*extsync.Link
	for rows.Next() {
		var (
			l        extsync.Link
			st       string
			synced   []byte
			proposed []byte
		)
		if err := rows.Scan(&l.ItemID, &l.ProjectID, &l.IssueKey, &l.IssueURL, &st, &synced, &proposed); err != nil {
			rows.Close()
			return nil, err
		}
		l.State = extsync.LinkState(st)
		var sy state
		if err := json.Unmarshal(synced, &sy); err != nil {
			rows.Close()
			return nil, err
		}
		l.Synced = sy.toState()
		if proposed != nil {
			var p state
			if err := json.Unmarshal(proposed, &p); err != nil {
				rows.Close()
				return nil, err
			}
			ps := p.toState()
			l.Proposed = &ps
		}
		out = append(out, &l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, l := range out {
		if err := s.loadProposals(ctx, l); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) loadProposals(ctx context.Context, l *extsync.Link) error {
	rows, err := s.pool.Query(ctx, "SELECT proposal_id, fields FROM link_proposals WHERE item_id = $1 ORDER BY position", l.ItemID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			p      extsync.Proposal
			fields []string
		)
		if err := rows.Scan(&p.ID, &fields); err != nil {
			return err
		}
		for _, f := range fields {
			p.Fields = append(p.Fields, extsync.Field(f))
		}
		l.Proposals = append(l.Proposals, p)
	}
	return rows.Err()
}

func (s *Store) one(ctx context.Context, where string, arg any) (*extsync.Link, error) {
	links, err := s.links(ctx, where, arg)
	if err != nil || len(links) == 0 {
		return nil, err
	}
	return links[0], nil
}

// LinkByItem implements extsync.Store.
func (s *Store) LinkByItem(ctx context.Context, itemID uuid.UUID) (*extsync.Link, error) {
	return s.one(ctx, "item_id = $1", itemID)
}

// LinkByIssue implements extsync.Store.
func (s *Store) LinkByIssue(ctx context.Context, key string) (*extsync.Link, error) {
	return s.one(ctx, "issue_key = $1", key)
}

// LinkByProposal implements extsync.Store.
func (s *Store) LinkByProposal(ctx context.Context, id uuid.UUID) (*extsync.Link, error) {
	return s.one(ctx, "item_id = (SELECT item_id FROM link_proposals WHERE proposal_id = $1)", id)
}

// ProjectLinks implements extsync.Store.
func (s *Store) ProjectLinks(ctx context.Context, projectID uuid.UUID) ([]*extsync.Link, error) {
	return s.links(ctx, "project_id = $1", projectID)
}

// PutLink implements extsync.Store. A link to the same issue from another
// item is replaced.
func (s *Store) PutLink(ctx context.Context, l *extsync.Link) error {
	synced, err := json.Marshal(fromState(l.Synced))
	if err != nil {
		return err
	}
	var proposed []byte
	if l.Proposed != nil {
		if proposed, err = json.Marshal(fromState(*l.Proposed)); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM links WHERE issue_key = $1 AND item_id <> $2", l.IssueKey, l.ItemID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO links (`+linkColumns+`, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (item_id) DO UPDATE SET
				project_id = EXCLUDED.project_id, issue_key = EXCLUDED.issue_key,
				issue_url = EXCLUDED.issue_url, state = EXCLUDED.state,
				synced = EXCLUDED.synced, proposed = EXCLUDED.proposed,
				updated_at = EXCLUDED.updated_at`,
			l.ItemID, l.ProjectID, l.IssueKey, l.IssueURL, string(l.State), synced, proposed, s.now())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM link_proposals WHERE item_id = $1", l.ItemID); err != nil {
			return err
		}
		for i, p := range l.Proposals {
			fields := make([]string, len(p.Fields))
			for j, f := range p.Fields {
				fields[j] = string(f)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO link_proposals (proposal_id, item_id, fields, position) VALUES ($1, $2, $3, $4)",
				p.ID, l.ItemID, fields, i); err != nil {
				return err
			}
		}
		return nil
	})
}

// SeenComment implements extsync.Store.
func (s *Store) SeenComment(ctx context.Context, key string) (bool, error) {
	var seen bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM copied_comments WHERE key = $1)", key).Scan(&seen)
	return seen, err
}

// MarkComment implements extsync.Store.
func (s *Store) MarkComment(ctx context.Context, key string) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO copied_comments (key, created_at) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING", key, s.now())
	return err
}

// Cursor implements extsync.Store. It is 0 before the first event.
func (s *Store) Cursor(ctx context.Context) (int64, error) {
	var seq int64
	err := s.pool.QueryRow(ctx, "SELECT seq FROM feed_cursor WHERE id = 1").Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// SetCursor implements extsync.Store.
func (s *Store) SetCursor(ctx context.Context, seq int64) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO feed_cursor (id, seq) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET seq = EXCLUDED.seq", seq)
	return err
}
