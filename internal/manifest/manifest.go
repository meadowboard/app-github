// Package manifest builds the app manifest that Meadowboard fetches when an
// admin installs or updates the app (specs/app-manifest.md in
// meadowboard/server).
package manifest

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/meadowboard/app-github/locales"
)

// ID is the app's manifest id. Its custom field values on items are
// namespaced by it.
const ID = "com.meadowboard.github"

// Custom field keys, declared in the manifest and set on linked items.
const (
	// FieldIssue holds the issue reference, such as "owner/repo#12".
	FieldIssue = "issue"
	// FieldIssueURL holds the issue's web URL.
	FieldIssueURL = "issue_url"
)

// Scopes are the scopes the app asks for. The app reads items, comments and
// projects, proposes the changes made on GitHub, sets its own custom fields,
// copies comments and names their authors.
var Scopes = []string{
	"comments:read",
	"comments:write",
	"items:read",
	"items:write",
	"members:read",
	"projects:read",
}

// Manifest is the subset of AppManifest the app uses.
type Manifest struct {
	ManifestVersion int           `json:"manifest_version"`
	ID              string        `json:"id"`
	NameKey         string        `json:"name_key"`
	DescriptionKey  string        `json:"description_key"`
	Publisher       Publisher     `json:"publisher"`
	Version         string        `json:"version"`
	License         string        `json:"license"`
	BaseURL         string        `json:"base_url"`
	Locales         []string      `json:"locales"`
	Scopes          []string      `json:"scopes"`
	CustomFields    []CustomField `json:"custom_fields"`
	UI              UI            `json:"ui"`
}

// UI holds the app's UI slots.
type UI struct {
	ItemSidePanel Slot `json:"item_side_panel"`
}

// Slot is a declarative UI slot: Meadowboard posts to Endpoint, relative to
// the base URL, and renders the tree the app answers with.
type Slot struct {
	Mode     string `json:"mode"`
	Endpoint string `json:"endpoint"`
}

// ItemPanelPath is the endpoint of the item side panel.
const ItemPanelPath = "/ui/item-panel"

// Publisher says who publishes the app.
type Publisher struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Contact string `json:"contact"`
}

// CustomField is a field the app sets on items.
type CustomField struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	LabelKey string `json:"label_key"`
}

// New returns the manifest of an app served at baseURL, an https URL
// without a query or fragment.
func New(baseURL, version string) (*Manifest, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("manifest: base URL %q must be an absolute URL without a query or fragment", baseURL)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("manifest: base URL %q must use https", baseURL)
	}
	return &Manifest{
		ManifestVersion: 1,
		ID:              ID,
		NameKey:         "app.name",
		DescriptionKey:  "app.description",
		Publisher: Publisher{
			Name:    "Meadowboard",
			URL:     "https://meadowboard.com",
			Contact: "hi@meadowboard.com",
		},
		Version: version,
		License: "Apache-2.0",
		BaseURL: baseURL,
		Locales: locales.Supported(),
		Scopes:  Scopes,
		CustomFields: []CustomField{
			{Key: FieldIssue, Type: "string", LabelKey: "fields.issue"},
			{Key: FieldIssueURL, Type: "url", LabelKey: "fields.issue_url"},
		},
		UI: UI{ItemSidePanel: Slot{Mode: "declarative", Endpoint: ItemPanelPath}},
	}, nil
}

// JSON returns the manifest as served.
func (m *Manifest) JSON() ([]byte, error) {
	return json.MarshalIndent(m, "", "  ")
}
