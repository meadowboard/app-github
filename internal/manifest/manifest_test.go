package manifest

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/meadowboard/sdk-go/meadowboard/gen"

	"github.com/meadowboard/app-github/locales"
)

func TestNew_MatchesTheAppManifestSchema(t *testing.T) {
	m, err := New("https://github-app.example.com", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.JSON()
	if err != nil {
		t.Fatal(err)
	}
	// The generated type rejects fields the schema doesn't know.
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got gen.AppManifest
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("manifest doesn't decode as AppManifest: %v\n%s", err, b)
	}
	if got.Id != ID || got.BaseUrl != "https://github-app.example.com" || got.Version != "1.2.3" {
		t.Errorf("got id %q, base_url %q, version %q", got.Id, got.BaseUrl, got.Version)
	}
	if got.Ui == nil || got.Ui.ItemSidePanel == nil {
		t.Errorf("no item side panel: %s", b)
	}
	if got.McpTools == nil || len(*got.McpTools) != 3 {
		t.Fatalf("tools = %+v, want 3", got.McpTools)
	}
	for _, tool := range *got.McpTools {
		if tool.ActForCaller == nil || !*tool.ActForCaller {
			t.Errorf("%s doesn't act for its caller", tool.Name)
		}
	}
	if len(got.Locales) == 0 || got.Locales[0] != "en" {
		t.Errorf("locales = %v, want en first", got.Locales)
	}
}

func TestNew_EveryMessageKeyIsInTheEnglishCatalogue(t *testing.T) {
	m, err := New("https://github-app.example.com", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	en, err := locales.Messages("en")
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{m.NameKey, m.DescriptionKey}
	for _, f := range m.CustomFields {
		keys = append(keys, f.LabelKey)
	}
	for _, tool := range m.MCPTools {
		keys = append(keys, tool.DescriptionKey)
	}
	for _, k := range keys {
		if en[k] == "" {
			t.Errorf("en.json has no message for %q", k)
		}
	}
}

func TestNew_RejectsBaseURLsMeadowboardWontAccept(t *testing.T) {
	for _, u := range []string{
		"",
		"github-app.example.com",
		"http://github-app.example.com",
		"https://github-app.example.com/?a=b",
		"https://github-app.example.com/#top",
	} {
		if _, err := New(u, "1.0.0"); err == nil {
			t.Errorf("New(%q) succeeded, want an error", u)
		}
	}
}
