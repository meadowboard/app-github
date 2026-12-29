package e2e

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	repo          = "acme/web"
	botLogin      = "meadowboard-bot"
	githubToken   = "ghp_e2e"
	webhookSecret = "e2e-github-webhook-secret" //nolint:gosec // a test value for the fake GitHub
	manifestID    = "com.meadowboard.github"
)

// scopes are the scopes the admin grants: everything the manifest asks
// for.
var scopes = []string{"comments:read", "comments:write", "items:read", "items:write", "members:read", "projects:read"}

func TestGitHub(t *testing.T) {
	appDB := os.Getenv("MEADOWBOARD_E2E_APP_URL")
	if appDB == "" {
		t.Skip("set MEADOWBOARD_E2E_APP_URL to an empty database for the app, or run scripts/e2e.sh")
	}
	stack := Start(t)
	owner := stack.Owner
	gh := startFakeGitHub(t, repo, botLogin, githubToken)

	project := newUUID()
	owner.Mutate(t, "createProject", map[string]any{"project_id": project, "key": "WEB", "name": "Web"})

	// Install the app the way an admin does: start it without
	// credentials, install it from its manifest, then restart it with
	// what the install returned and the GitHub settings.
	bin := buildApp(t)
	listen := "127.0.0.1:" + freePort(t)
	base := stack.Expose(t, "http://"+listen)
	env := []string{"MEADOWBOARD_GITHUB_ADDR=" + listen, "MEADOWBOARD_GITHUB_BASE_URL=" + base}
	stop := runApp(t, bin, env)
	waitFor(t, 15*time.Second, "the app to serve its manifest", func() bool {
		resp, err := stack.HTTPClient().Get(base + "/manifest.json")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	inst := stack.Install(t, base+"/manifest.json", scopes)
	stop()
	routes, _ := json.Marshal([]map[string]any{{"project_id": project, "repository": repo, "import_issues": true, "create_issues": true}})
	runApp(t, bin, append(env,
		"MEADOWBOARD_URL="+stack.URL,
		"MEADOWBOARD_CLIENT_ID="+inst.OAuthClient.ClientID,
		"MEADOWBOARD_CLIENT_SECRET="+inst.OAuthClient.ClientSecret,
		"MEADOWBOARD_SIGNING_SECRET="+inst.WebhookSecret.Secret,
		"DATABASE_URL="+appDB,
		"GITHUB_TOKEN="+githubToken,
		"GITHUB_API_URL="+gh.URL,
		"GITHUB_WEBHOOK_SECRET="+webhookSecret,
		"MEADOWBOARD_GITHUB_ROUTES="+string(routes),
	))
	hook := func(event string, payload any) {
		t.Helper()
		sendGitHubWebhook(t, stack, base+"/hooks/github", event, payload)
	}

	// A new item becomes an issue, and the item shows the issue.
	item := newUUID()
	owner.Mutate(t, "createItem", map[string]any{"item_id": item, "project_id": project,
		"title": "Checkout button does nothing", "body_md": "Clicking **Pay** has no effect."})
	waitFor(t, 30*time.Second, "the issue for the new item", func() bool {
		is, ok := gh.Issue("1")
		return ok && is.Title == "Checkout button does nothing"
	})
	waitFor(t, 30*time.Second, "the item to show its issue", func() bool {
		f := getItem(t, owner, item).Item.CustomFields[manifestID]
		return strings.Contains(string(f["issue"]), repo+"#1") && strings.Contains(string(f["issue_url"]), "/issues/1")
	})

	// Changes in Meadowboard go straight to the issue.
	owner.Mutate(t, "updateItemFields", map[string]any{"item_id": item, "fields": map[string]any{"title": "Checkout button does nothing on Safari"}})
	waitFor(t, 30*time.Second, "the issue's new title", func() bool {
		is, _ := gh.Issue("1")
		return is.Title == "Checkout button does nothing on Safari"
	})
	owner.Mutate(t, "addComment", map[string]any{"comment_id": newUUID(), "item_id": item, "body_md": "Reproduced on Safari 18."})
	waitFor(t, 30*time.Second, "the comment on the issue", func() bool {
		return len(gh.Comments(1, "Reproduced on Safari 18.")) == 1
	})

	// Changes on GitHub come back as proposals.
	is, _ := gh.Edit("1", func(is *fakeIssue) { is.Title = "Checkout button does nothing on Safari and Firefox" })
	hook("issues", issuePayload("edited", is, "octocat"))
	var edit proposal
	waitFor(t, 30*time.Second, "the proposed title", func() bool {
		for _, p := range listProposals(t, owner, "?item="+item) {
			if p.Mutation.Name == "updateItemFields" && p.Proposer == inst.AppID {
				edit = p
				return true
			}
		}
		return false
	})
	if f, _ := edit.Mutation.Args["fields"].(map[string]any); f["title"] != "Checkout button does nothing on Safari and Firefox" {
		t.Fatalf("proposed fields = %v", edit.Mutation.Args["fields"])
	}
	owner.Mutate(t, "approveProposal", map[string]any{"proposal_id": edit.ID})
	if got := getItem(t, owner, item).Item.Title; got != "Checkout button does nothing on Safari and Firefox" {
		t.Fatalf("title after approving = %q", got)
	}

	// Comments on GitHub are copied to the item, and the app's own comments
	// aren't copied back.
	c := gh.Comment(1, "Same here on Firefox 140.", "octocat")
	hook("issue_comment", commentPayload(is, c))
	mine := gh.Comments(1, "Reproduced on Safari 18.")[0]
	hook("issue_comment", commentPayload(is, mine))
	waitFor(t, 30*time.Second, "the comment from GitHub", func() bool {
		return len(itemComments(t, owner, item, "Same here on Firefox 140.")) == 1
	})
	time.Sleep(2 * time.Second)
	if n := len(itemComments(t, owner, item, "Reproduced on Safari 18.")); n != 1 {
		t.Fatalf("the item has %d copies of its own comment, want 1", n)
	}

	// Rejecting a change made on GitHub puts Meadowboard's value back on
	// the issue.
	is, _ = gh.Edit("1", func(is *fakeIssue) { b := "Never mind, works for me."; is.Body = &b })
	hook("issues", issuePayload("edited", is, "mallory"))
	var bodyEdit proposal
	waitFor(t, 30*time.Second, "the proposed body", func() bool {
		for _, p := range listProposals(t, owner, "?status=open&item="+item) {
			if p.Mutation.Name == "updateItemFields" && p.Proposer == inst.AppID {
				bodyEdit = p
				return true
			}
		}
		return false
	})
	owner.Mutate(t, "rejectProposal", map[string]any{"proposal_id": bodyEdit.ID})
	waitFor(t, 30*time.Second, "the issue's body to be restored", func() bool {
		is, _ := gh.Issue("1")
		return is.Body != nil && strings.Contains(*is.Body, "Clicking **Pay** has no effect.")
	})

	// A new issue on GitHub is proposed as a new item; approving it links
	// the new item to the issue.
	opened := gh.Open("Search ignores accents", "Searching for café finds nothing.", "octocat")
	hook("issues", issuePayload("opened", opened, "octocat"))
	var create proposal
	waitFor(t, 30*time.Second, "the proposed item", func() bool {
		for _, p := range listProposals(t, owner, "?status=open") {
			if p.Mutation.Name == "createItem" && p.Proposer == inst.AppID && p.Mutation.Args["title"] == "Search ignores accents" {
				create = p
				return true
			}
		}
		return false
	})
	owner.Mutate(t, "approveProposal", map[string]any{"proposal_id": create.ID})
	imported := str(create.Mutation.Args["item_id"])
	waitFor(t, 30*time.Second, "the imported item to show its issue", func() bool {
		f := getItem(t, owner, imported).Item.CustomFields[manifestID]
		return strings.Contains(string(f["issue"]), fmt.Sprintf("%s#%d", repo, opened.Number))
	})

	// A confidential item is never copied to GitHub: the app can't see it.
	issuesBefore := gh.Count()
	owner.Mutate(t, "createItem", map[string]any{"item_id": newUUID(), "project_id": project,
		"title": "Payment provider credentials leaked", "confidential": true})
	marker := newUUID()
	owner.Mutate(t, "createItem", map[string]any{"item_id": marker, "project_id": project, "title": "Marker after the confidential item"})
	waitFor(t, 30*time.Second, "the issue for the item after the confidential one", func() bool {
		return gh.Count() > issuesBefore
	})
	if gh.HasTitle("Payment provider credentials leaked") {
		t.Fatal("the confidential item was copied to GitHub")
	}

	// A pull request that names the item is linked in the side panel, and
	// merging it proposes closing the item.
	ref := fmt.Sprintf("WEB-%d", getItem(t, owner, item).Item.Number)
	pr := map[string]any{
		"number": 7, "html_url": "https://github.com/" + repo + "/pull/7", "title": "Fix the checkout button",
		"body": "Fixes " + ref + ".", "state": "open", "merged": false, "updated_at": time.Now().UTC(),
		"head": map[string]any{"ref": strings.ToLower(ref) + "-checkout"},
	}
	hook("pull_request", map[string]any{"action": "opened", "pull_request": pr, "repository": repository()})
	waitFor(t, 30*time.Second, "the pull request in the side panel", func() bool {
		var panel struct {
			Tree json.RawMessage `json:"tree"`
		}
		status, _ := owner.Try(t, "POST", "/v1/apps/"+inst.AppID+"/ui", map[string]any{"slot": "item_side_panel", "item_id": item}, &panel)
		return status == http.StatusOK && strings.Contains(string(panel.Tree), "Fix the checkout button")
	})
	pr["state"], pr["merged"], pr["updated_at"] = "closed", true, time.Now().UTC()
	hook("pull_request", map[string]any{"action": "closed", "pull_request": pr, "repository": repository()})
	statuses := projectStatuses(t, owner, project)
	waitFor(t, 30*time.Second, "the proposal to close the item", func() bool {
		for _, p := range listProposals(t, owner, "?item="+item) {
			if p.Mutation.Name == "setStatus" && p.Proposer == inst.AppID && statuses[str(p.Mutation.Args["status_id"])] == "done" {
				return true
			}
		}
		return false
	})

	// Closing the item in Meadowboard closes the issue as completed.
	for id, category := range statuses {
		if category == "done" {
			owner.Mutate(t, "setStatus", map[string]any{"item_id": item, "status_id": id})
			break
		}
	}
	waitFor(t, 30*time.Second, "the issue to close", func() bool {
		is, _ := gh.Issue("1")
		return is.State == "closed" && is.StateReason != nil && *is.StateReason == "completed"
	})

	testAgentTools(t, stack, gh, project, inst.AppID)

	// A forged webhook is refused.
	body, _ := json.Marshal(issuePayload("edited", is, "mallory"))
	req, _ := http.NewRequest("POST", base+"/hooks/github", bytes.NewReader(body))
	req.Header.Set("X-GitHub-Event", "issues")
	req.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64))
	resp, err := stack.HTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged webhook: status %d, want 401", resp.StatusCode)
	}
}

// testAgentTools links an issue and a pull request that already exist, as an
// agent whose changes need a review.
func testAgentTools(t *testing.T, stack *Stack, gh *fakeGitHub, project, appID string) {
	t.Helper()
	owner := stack.Owner
	// The agent acts for the owner, who can't review its changes.
	reviewer := stack.Invite(t, "reviewer@example.com")
	agent := stack.Agent(t, "Linker", scopes)
	call := func(tool string, args map[string]any) (out struct {
		IsError    bool            `json:"isError"`
		Structured json.RawMessage `json:"structuredContent"`
		Content    []struct {
			Text string `json:"text"`
		} `json:"content"`
	}) {
		t.Helper()
		agent.Do(t, "POST", "/v1/app-tools/github__"+tool, map[string]any{"arguments": args}, &out, http.StatusOK)
		return out
	}

	// The item starts confidential, so the app doesn't create an issue for
	// it, and neither the app nor the agent sees it.
	item := newUUID()
	owner.Mutate(t, "createItem", map[string]any{"item_id": item, "project_id": project, "title": "Login loops", "confidential": true})
	existing := gh.Open("Login loops forever", "", "octocat")
	key := fmt.Sprintf("%s#%d", repo, existing.Number)
	if res := call("link_issue", map[string]any{"item_id": item, "issue": key}); !res.IsError || !strings.Contains(res.Content[0].Text, "item.not_found") {
		t.Fatalf("linking a confidential item = %+v", res)
	}
	owner.Mutate(t, "setConfidential", map[string]any{"item_id": item, "confidential": false, "embargo_until": nil})

	// The agent's request waits for a review, and nothing syncs until then.
	res := call("link_issue", map[string]any{"item_id": item, "issue": key})
	var linked struct {
		Status     string `json:"status"`
		ProposalID string `json:"proposal_id"`
	}
	if err := json.Unmarshal(res.Structured, &linked); err != nil || res.IsError || linked.Status != "proposed" {
		t.Fatalf("link_issue = %+v %s", res, res.Structured)
	}
	if f := getItem(t, owner, item).Item.CustomFields[manifestID]; len(f) != 0 {
		t.Fatalf("the item shows an issue before the review: %v", f)
	}

	// Approving it links the two. The issue stays as it is, and its title is
	// proposed for the item.
	reviewer.Mutate(t, "approveProposal", map[string]any{"proposal_id": linked.ProposalID})
	waitFor(t, 30*time.Second, "the issue's title to be proposed", func() bool {
		for _, p := range listProposals(t, owner, "?status=open&item="+item) {
			if f, _ := p.Mutation.Args["fields"].(map[string]any); p.Proposer == appID && f["title"] == "Login loops forever" {
				return true
			}
		}
		return false
	})
	if is, _ := gh.Issue(fmt.Sprint(existing.Number)); is.Title != "Login loops forever" {
		t.Fatalf("linking changed the issue's title to %q", is.Title)
	}

	if res := call("link_pull_request", map[string]any{"item_id": item, "pull_request": repo + "#77"}); res.IsError {
		t.Fatalf("link_pull_request = %+v", res)
	}
	got := string(call("get_links", map[string]any{"item_id": item}).Structured)
	for _, want := range []string{key, `"linked"`, "/pull/77", "Keep the session alive"} {
		if !strings.Contains(got, want) {
			t.Errorf("get_links = %s, want %s in it", got, want)
		}
	}

	// From now on the two are in sync.
	owner.Mutate(t, "updateItemFields", map[string]any{"item_id": item, "fields": map[string]any{"title": "Login loops on Safari"}})
	waitFor(t, 30*time.Second, "the linked issue's new title", func() bool {
		is, _ := gh.Issue(fmt.Sprint(existing.Number))
		return is.Title == "Login loops on Safari"
	})
}

func repository() map[string]any {
	return map[string]any{"full_name": repo, "html_url": "https://github.com/" + repo}
}

func issuePayload(action string, is fakeIssue, sender string) map[string]any {
	return map[string]any{"action": action, "issue": is, "repository": repository(), "sender": map[string]string{"login": sender}}
}

func commentPayload(is fakeIssue, c fakeComment) map[string]any {
	return map[string]any{"action": "created", "issue": is, "comment": c, "repository": repository(), "sender": c.User}
}

func sendGitHubWebhook(t *testing.T, stack *Stack, url, event string, payload any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write(body)
	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-GitHub-Delivery", newUUID())
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := stack.HTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("%s webhook: status %d, want 202", event, resp.StatusCode)
	}
}

type proposal struct {
	ID       string `json:"id"`
	Proposer string `json:"proposer_actor_id"`
	Status   string `json:"status"`
	Mutation struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"mutation"`
}

func listProposals(t *testing.T, s *Session, query string) []proposal {
	t.Helper()
	var res struct {
		Proposals []proposal `json:"proposals"`
	}
	s.Do(t, "GET", "/v1/proposals"+query, nil, &res, http.StatusOK)
	return res.Proposals
}

type itemDetail struct {
	Item struct {
		Number       int                                   `json:"number"`
		Title        string                                `json:"title"`
		StatusID     string                                `json:"status_id"`
		CustomFields map[string]map[string]json.RawMessage `json:"custom_fields"`
	} `json:"item"`
}

func getItem(t *testing.T, s *Session, id string) itemDetail {
	t.Helper()
	var d itemDetail
	s.Do(t, "GET", "/v1/items/"+id, nil, &d, http.StatusOK)
	return d
}

func itemComments(t *testing.T, s *Session, item, text string) []string {
	t.Helper()
	var res struct {
		Comments []struct {
			Body string `json:"body_md"`
		} `json:"comments"`
	}
	s.Do(t, "GET", "/v1/items/"+item+"/comments", nil, &res, http.StatusOK)
	var out []string
	for _, c := range res.Comments {
		if strings.Contains(c.Body, text) {
			out = append(out, c.Body)
		}
	}
	return out
}

// projectStatuses returns the project's status ids with their categories.
func projectStatuses(t *testing.T, s *Session, project string) map[string]string {
	t.Helper()
	var res struct {
		Statuses []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
		} `json:"statuses"`
	}
	s.Do(t, "GET", "/v1/projects/"+project, nil, &res, http.StatusOK)
	out := map[string]string{}
	for _, st := range res.Statuses {
		out[st.ID] = st.Category
	}
	if !slices.Contains(mapsValues(out), "done") {
		t.Fatalf("project has no done status: %v", out)
	}
	return out
}

func mapsValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func str(v any) string { s, _ := v.(string); return s }

// buildApp builds the app's binary.
func buildApp(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "meadowboard-github")
	cmd := exec.Command("go", "build", "-o", bin, "../cmd/meadowboard-github") //nolint:gosec // a path in the test's temporary directory
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// runApp starts the app and returns a function that stops it. It is also
// stopped when the test ends.
func runApp(t *testing.T, bin string, env []string) func() {
	t.Helper()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), env...)
	logs := &strings.Builder{}
	cmd.Stdout, cmd.Stderr = logs, logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
	}
	t.Cleanup(func() {
		stop()
		if t.Failed() || os.Getenv("MEADOWBOARD_E2E_LOGS") != "" {
			t.Logf("app log:\n%s", logs.String())
		}
	})
	return stop
}
