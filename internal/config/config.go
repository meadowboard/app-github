// Package config reads the app's configuration from the environment.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// Config is the app's configuration.
type Config struct {
	// BaseURL is the https URL Meadowboard reaches the app at.
	BaseURL string
	// Addr is the address to listen on.
	Addr string
	// Locale is the language of the text the app writes.
	Locale string

	// Sync is nil until the app has been installed and given its
	// credentials; until then the app only serves its manifest.
	Sync *Sync
}

// Sync is what the app needs to sync.
type Sync struct {
	MeadowboardURL string
	ClientID       string
	ClientSecret   string
	DatabaseURL    string
	GitHubToken    string
	GitHubAPIURL   string
	WebhookSecret  string
	// SigningSecret is the app's signing secret ("whsec_…"), from the
	// install, which signs Meadowboard's requests for the side panel.
	SigningSecret string
	Routes        []Route
}

// Route connects a project with a repository.
type Route struct {
	ProjectID    uuid.UUID `json:"project_id"`
	Repository   string    `json:"repository"`
	ImportIssues bool      `json:"import_issues"`
	CreateIssues bool      `json:"create_issues"`
}

// Load reads the configuration with getenv, usually os.Getenv.
func Load(getenv func(string) string) (*Config, error) {
	c := &Config{
		BaseURL: getenv("MEADOWBOARD_GITHUB_BASE_URL"),
		Addr:    getenv("MEADOWBOARD_GITHUB_ADDR"),
		Locale:  getenv("MEADOWBOARD_GITHUB_LOCALE"),
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	if c.Locale == "" {
		c.Locale = "en"
	}
	if getenv("MEADOWBOARD_CLIENT_ID") == "" {
		return c, nil
	}

	s := &Sync{
		MeadowboardURL: strings.TrimSuffix(getenv("MEADOWBOARD_URL"), "/"),
		ClientID:       getenv("MEADOWBOARD_CLIENT_ID"),
		ClientSecret:   getenv("MEADOWBOARD_CLIENT_SECRET"),
		DatabaseURL:    getenv("DATABASE_URL"),
		GitHubToken:    getenv("GITHUB_TOKEN"),
		GitHubAPIURL:   getenv("GITHUB_API_URL"),
		WebhookSecret:  getenv("GITHUB_WEBHOOK_SECRET"),
		SigningSecret:  getenv("MEADOWBOARD_SIGNING_SECRET"),
	}
	var missing []string
	for name, v := range map[string]string{
		"MEADOWBOARD_URL":            s.MeadowboardURL,
		"MEADOWBOARD_CLIENT_SECRET":  s.ClientSecret,
		"MEADOWBOARD_SIGNING_SECRET": s.SigningSecret,
		"DATABASE_URL":               s.DatabaseURL,
		"GITHUB_TOKEN":               s.GitHubToken,
		"GITHUB_WEBHOOK_SECRET":      s.WebhookSecret,
		"MEADOWBOARD_GITHUB_ROUTES":  getenv("MEADOWBOARD_GITHUB_ROUTES"),
	} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		return nil, fmt.Errorf("config: MEADOWBOARD_CLIENT_ID is set, so these are needed too: %s", strings.Join(missing, ", "))
	}
	if u, err := url.Parse(s.MeadowboardURL); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return nil, fmt.Errorf("config: MEADOWBOARD_URL %q must be the workspace's URL, such as https://acme.meadowboard.com", s.MeadowboardURL)
	}
	routes, err := parseRoutes(getenv("MEADOWBOARD_GITHUB_ROUTES"))
	if err != nil {
		return nil, err
	}
	s.Routes = routes
	c.Sync = s
	return c, nil
}

func parseRoutes(v string) ([]Route, error) {
	dec := json.NewDecoder(strings.NewReader(v))
	dec.DisallowUnknownFields()
	var routes []Route
	if err := dec.Decode(&routes); err != nil {
		return nil, fmt.Errorf("config: MEADOWBOARD_GITHUB_ROUTES: %w", err)
	}
	projects, repos := map[uuid.UUID]bool{}, map[string]bool{}
	for i, r := range routes {
		owner, name, ok := strings.Cut(r.Repository, "/")
		if r.ProjectID == uuid.Nil || !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			return nil, fmt.Errorf("config: MEADOWBOARD_GITHUB_ROUTES[%d] needs a project_id and a repository such as \"owner/repo\"", i)
		}
		key := strings.ToLower(r.Repository)
		if projects[r.ProjectID] || repos[key] {
			return nil, errors.New("config: MEADOWBOARD_GITHUB_ROUTES connects a project or a repository twice")
		}
		projects[r.ProjectID], repos[key] = true, true
	}
	return routes, nil
}
