package panel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/meadowboard/sdk-go/extsync"
	"github.com/meadowboard/sdk-go/webhooks"

	"github.com/meadowboard/app-github/internal/devlinks"
	"github.com/meadowboard/app-github/internal/messages"
)

var item = uuid.MustParse("0193c9e2-0000-7000-8000-000000000001")

type fakeLinks struct {
	issue *extsync.Link
	dev   []devlinks.Link
}

func (f *fakeLinks) LinkByItem(context.Context, uuid.UUID) (*extsync.Link, error) {
	return f.issue, nil
}
func (f *fakeLinks) DevLinks(context.Context, uuid.UUID) ([]devlinks.Link, error) { return f.dev, nil }

func en(t *testing.T) *messages.Messages {
	m, err := messages.New("en")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRender(t *testing.T) {
	links := &fakeLinks{
		issue: &extsync.Link{State: extsync.Linked, IssueKey: "octo/hello#1", IssueURL: "https://github.com/octo/hello/issues/1"},
		dev: []devlinks.Link{
			{Kind: devlinks.PullRequest, Ref: "5", Title: "Fix crash", State: "merged", URL: "https://github.com/octo/hello/pull/5"},
			{Kind: devlinks.Commit, Ref: "0123456789abcdef", Title: "Fix crash", URL: "https://github.com/octo/hello/commit/0123456789abcdef"},
			{Kind: devlinks.Branch, Ref: "mdw-1-crash", URL: "https://github.com/octo/hello/tree/mdw-1-crash"},
		},
	}
	h := &Handler{Links: links}
	tree, err := h.Render(context.Background(), item, en(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range tree.Children {
		switch n.Type {
		case "link":
			got = append(got, "link:"+n.Label)
		case "text":
			got = append(got, "text:"+n.Text)
		case "list":
			for _, c := range n.Children {
				got = append(got, "  "+c.Label+" -> "+c.Href)
			}
		default:
			got = append(got, n.Type)
		}
	}
	want := []string{
		"link:Issue octo/hello#1",
		"divider", "text:Pull requests", "  #5 Fix crash (merged) -> https://github.com/octo/hello/pull/5",
		"divider", "text:Branches", "  mdw-1-crash -> https://github.com/octo/hello/tree/mdw-1-crash",
		"divider", "text:Commits", "  0123456 Fix crash -> https://github.com/octo/hello/commit/0123456789abcdef",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("tree:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRender_Empty(t *testing.T) {
	tree, err := (&Handler{Links: &fakeLinks{}}).Render(context.Background(), item, en(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Children) != 1 || tree.Children[0].Type != "text" || tree.Children[0].Text == "" {
		t.Errorf("tree = %+v", tree)
	}
}

func TestRender_StaysWithinTheNodeLimit(t *testing.T) {
	links := &fakeLinks{}
	for i := range 500 {
		links.dev = append(links.dev, devlinks.Link{Kind: devlinks.Commit, Ref: fmt.Sprintf("%040d", i), Title: strings.Repeat("x", 300), URL: "https://github.com/c"})
	}
	tree, err := (&Handler{Links: links}).Render(context.Background(), item, en(t))
	if err != nil {
		t.Fatal(err)
	}
	var count func(Node) int
	count = func(n Node) int {
		c := 1
		for _, ch := range n.Children {
			c += count(ch)
		}
		return c
	}
	if c := count(tree); c > 200 {
		t.Errorf("%d nodes", c)
	}
	for _, n := range tree.Children[2].Children {
		if len([]rune(n.Label)) > 200 {
			t.Errorf("label of %d characters", len([]rune(n.Label)))
		}
	}
}

func TestServeHTTP_VerifiesTheSignature(t *testing.T) {
	key := make([]byte, 32)
	secret := "whsec_" + base64.StdEncoding.EncodeToString(key)
	v, err := webhooks.NewVerifier(secret)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Verifier: v, Links: &fakeLinks{}, Messages: func(string) *messages.Messages { return en(t) }}
	body := fmt.Sprintf(`{"action":null,"context":{"slot":"item_side_panel","item_id":%q,"locale":"en"}}`, item)

	for _, tt := range []struct {
		name   string
		sign   bool
		status int
	}{{"signed", true, 200}, {"unsigned", false, 401}} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/ui/item-panel", strings.NewReader(body))
			id, ts := uuid.NewString(), strconv.FormatInt(time.Now().Unix(), 10)
			req.Header.Set("webhook-id", id)
			req.Header.Set("webhook-timestamp", ts)
			sig := "v1,AAAA"
			if tt.sign {
				mac := hmac.New(sha256.New, key)
				mac.Write([]byte(id + "." + ts + "." + body))
				sig = "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
			}
			req.Header.Set("webhook-signature", sig)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			if tt.status == 200 {
				var n Node
				if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil || n.Type != "card" {
					t.Errorf("body = %s", w.Body)
				}
			}
		})
	}
}
