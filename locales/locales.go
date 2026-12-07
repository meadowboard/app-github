// Package locales holds the app's ICU MessageFormat catalogues. en.json is
// the source; other languages come from Weblate.
package locales

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
)

//go:embed *.json
var files embed.FS

// FS serves the catalogues as <locale>.json.
var FS fs.FS = files

// Supported returns the locales that have a catalogue, sorted, with en first.
func Supported() []string {
	entries, _ := fs.ReadDir(files, ".")
	out := []string{"en"}
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && name != "en" {
			out = append(out, name)
		}
	}
	return out
}

// Messages returns the catalogue of one locale.
func Messages(locale string) (map[string]string, error) {
	b, err := fs.ReadFile(files, locale+".json")
	if err != nil {
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("locales: %s.json: %w", locale, err)
	}
	return m, nil
}
