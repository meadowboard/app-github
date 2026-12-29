package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"log"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/meadowboard/sdk-go/extsync"

	"github.com/meadowboard/sdk-go/devlinks"
)

// The tests run against the newest supported PostgreSQL. Set
// MB_TEST_PG_IMAGE (for example postgres:16) to test another version.
// They are skipped with go test -short.
const defaultImage = "postgres:19"

var adminDSN string

func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run())
	}
	image := os.Getenv("MB_TEST_PG_IMAGE")
	if image == "" {
		image = defaultImage
	}
	ctx := context.Background()
	c, err := tcpostgres.Run(ctx, image,
		tcpostgres.WithDatabase("postgres"),
		tcpostgres.WithUsername("app"),
		tcpostgres.WithPassword("app"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		log.Fatalf("start %q: %v", image, err) //nolint:gosec // the image name comes from the developer's own environment
	}
	if adminDSN, err = c.ConnectionString(ctx, "sslmode=disable"); err != nil {
		log.Fatal(err)
	}
	code := m.Run()
	_ = testcontainers.TerminateContainer(c)
	os.Exit(code)
}

// open returns a Store on a new, empty database.
func open(t *testing.T) *Store {
	t.Helper()
	if testing.Short() {
		t.Skip("needs PostgreSQL (run without -short)")
	}
	ctx := context.Background()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	name := "test_" + hex.EncodeToString(b)
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(adminDSN)
	u.Path = "/" + name
	s, err := Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

var (
	item1   = uuid.MustParse("0193c9e2-0000-7000-8000-000000000001")
	item2   = uuid.MustParse("0193c9e2-0000-7000-8000-000000000002")
	project = uuid.MustParse("0193c9e2-0000-7000-8000-0000000000b1")
	prop1   = uuid.MustParse("0193c9e2-0000-7000-8000-0000000000c1")
	prop2   = uuid.MustParse("0193c9e2-0000-7000-8000-0000000000c2")
)

func TestStore_Links(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	if l, err := s.LinkByItem(ctx, item1); err != nil || l != nil {
		t.Fatalf("empty store: %+v, %v", l, err)
	}
	proposed := extsync.State{Title: "Theirs", Closed: true, NotPlanned: true}
	want := &extsync.Link{
		ItemID: item1, ProjectID: project, IssueKey: "octo/hello#1", IssueURL: "https://github.com/octo/hello/issues/1",
		State:     extsync.Linked,
		Synced:    extsync.State{Title: "Crash", Body: "Steps"},
		Proposed:  &proposed,
		Proposals: []extsync.Proposal{{ID: prop2, Fields: []extsync.Field{extsync.FieldTitle, extsync.FieldBody}}, {ID: prop1, Fields: []extsync.Field{extsync.FieldClosed}}},
	}
	if err := s.PutLink(ctx, want); err != nil {
		t.Fatal(err)
	}
	for name, get := range map[string]func() (*extsync.Link, error){
		"item":     func() (*extsync.Link, error) { return s.LinkByItem(ctx, item1) },
		"issue":    func() (*extsync.Link, error) { return s.LinkByIssue(ctx, "octo/hello#1") },
		"proposal": func() (*extsync.Link, error) { return s.LinkByProposal(ctx, prop1) },
	} {
		got, err := get()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("by %s: %+v, %v; want %+v", name, got, err, want)
		}
	}
	links, err := s.ProjectLinks(ctx, project)
	if err != nil || len(links) != 1 {
		t.Fatalf("project links: %v, %v", links, err)
	}

	// Updating replaces the proposals.
	want.State = extsync.Pending
	want.Proposed = nil
	want.Proposals = nil
	if err := s.PutLink(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.LinkByItem(ctx, item1)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("after update: %+v, %v; want %+v", got, err, want)
	}
	if l, _ := s.LinkByProposal(ctx, prop1); l != nil {
		t.Errorf("old proposal still finds %+v", l)
	}

	// Linking the issue to another item replaces the first link.
	other := *want
	other.ItemID = item2
	if err := s.PutLink(ctx, &other); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.LinkByItem(ctx, item1); l != nil {
		t.Errorf("first link still there: %+v", l)
	}
	if l, _ := s.LinkByIssue(ctx, "octo/hello#1"); l == nil || l.ItemID != item2 {
		t.Errorf("issue links %+v", l)
	}
}

func TestStore_CommentsAndCursor(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if seen, err := s.SeenComment(ctx, "tracker:1"); err != nil || seen {
		t.Fatalf("seen = %v, %v", seen, err)
	}
	for range 2 {
		if err := s.MarkComment(ctx, "tracker:1"); err != nil {
			t.Fatal(err)
		}
	}
	if seen, err := s.SeenComment(ctx, "tracker:1"); err != nil || !seen {
		t.Errorf("seen = %v, %v", seen, err)
	}

	if cur, err := s.Cursor(ctx); err != nil || cur != 0 {
		t.Fatalf("cursor = %d, %v", cur, err)
	}
	for _, seq := range []int64{41, 42} {
		if err := s.SetCursor(ctx, seq); err != nil {
			t.Fatal(err)
		}
	}
	if cur, err := s.Cursor(ctx); err != nil || cur != 42 {
		t.Errorf("cursor = %d, %v", cur, err)
	}
}

func TestOpen_MigratesOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.migrate(ctx); err != nil {
		t.Fatalf("second migration: %v", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&n); err != nil || n != 3 {
		t.Errorf("schema_migrations rows = %d, %v", n, err)
	}
}

func TestStore_DevLinks(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	t1 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	pr := devlinks.Link{ItemID: item1, Kind: devlinks.PullRequest, Repository: "octo/hello", Ref: "5", URL: "https://github.com/octo/hello/pull/5", Title: "Fix", State: "open", UpdatedAt: t1}
	commit := devlinks.Link{ItemID: item1, Kind: devlinks.Commit, Repository: "octo/hello", Ref: "abc", URL: "https://github.com/c/abc", Title: "Fix", UpdatedAt: t1.Add(time.Minute)}
	for _, l := range []devlinks.Link{pr, commit} {
		if err := s.PutDevLink(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	pr.State, pr.UpdatedAt = "merged", t1.Add(2*time.Minute)
	if err := s.PutDevLink(ctx, pr); err != nil {
		t.Fatal(err)
	}
	got, err := s.DevLinks(ctx, item1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []devlinks.Link{pr, commit}; !reflect.DeepEqual(got, want) {
		t.Errorf("links = %+v, want %+v", got, want)
	}
	if got, err := s.PullRequestLinks(ctx, "octo/hello", "5"); err != nil || !reflect.DeepEqual(got, []devlinks.Link{pr}) {
		t.Errorf("links of the pull request = %+v, %v", got, err)
	}
	if got, err := s.PullRequestLinks(ctx, "octo/hello", "abc"); err != nil || len(got) != 0 {
		t.Errorf("a commit was found as a pull request: %+v, %v", got, err)
	}
	if other, _ := s.DevLinks(ctx, item2); len(other) != 0 {
		t.Errorf("another item has %+v", other)
	}
}
