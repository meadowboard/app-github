package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func full() map[string]string {
	return map[string]string{
		"MEADOWBOARD_GITHUB_BASE_URL": "https://gh.example.com",
		"MEADOWBOARD_URL":             "https://acme.meadowboard.com/",
		"MEADOWBOARD_CLIENT_ID":       "0193c9e2-0000-7000-8000-000000000001",
		"MEADOWBOARD_CLIENT_SECRET":   "mbcs_x",
		"MEADOWBOARD_SIGNING_SECRET":  "whsec_AAAA",
		"DATABASE_URL":                "postgres://localhost/app",
		"GITHUB_TOKEN":                "ghp_x",
		"GITHUB_WEBHOOK_SECRET":       "shh",
		"MEADOWBOARD_GITHUB_ROUTES":   `[{"project_id":"0193c9e2-0000-7000-8000-0000000000b1","repository":"octo/hello","import_issues":true}]`,
	}
}

func TestLoad_WithoutCredentialsOnlyServesTheManifest(t *testing.T) {
	c, err := Load(env(map[string]string{"MEADOWBOARD_GITHUB_BASE_URL": "https://gh.example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Sync != nil || c.Addr != ":8080" || c.Locale != "en" {
		t.Errorf("config = %+v", c)
	}
}

func TestLoad_Full(t *testing.T) {
	c, err := Load(env(full()))
	if err != nil {
		t.Fatal(err)
	}
	s := c.Sync
	if s == nil || s.MeadowboardURL != "https://acme.meadowboard.com" || len(s.Routes) != 1 ||
		s.Routes[0].Repository != "octo/hello" || !s.Routes[0].ImportIssues || s.Routes[0].CreateIssues {
		t.Errorf("sync = %+v", s)
	}
}

func TestLoad_Rejects(t *testing.T) {
	tests := []struct {
		name string
		key  string
		val  string
		want string
	}{
		{"missing secret", "GITHUB_WEBHOOK_SECRET", "", "GITHUB_WEBHOOK_SECRET"},
		{"bad url", "MEADOWBOARD_URL", "acme", "MEADOWBOARD_URL"},
		{"bad routes", "MEADOWBOARD_GITHUB_ROUTES", `{}`, "ROUTES"},
		{"unknown route field", "MEADOWBOARD_GITHUB_ROUTES", `[{"project_id":"0193c9e2-0000-7000-8000-0000000000b1","repository":"a/b","sync":true}]`, "ROUTES"},
		{"bad repository", "MEADOWBOARD_GITHUB_ROUTES", `[{"project_id":"0193c9e2-0000-7000-8000-0000000000b1","repository":"a"}]`, "repository"},
		{"twice", "MEADOWBOARD_GITHUB_ROUTES", `[{"project_id":"0193c9e2-0000-7000-8000-0000000000b1","repository":"a/b"},{"project_id":"0193c9e2-0000-7000-8000-0000000000b2","repository":"A/b"}]`, "twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := full()
			m[tt.key] = tt.val
			if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}
