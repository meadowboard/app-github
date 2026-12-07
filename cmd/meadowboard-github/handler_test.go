package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/meadowboard/app-github/internal/manifest"
)

func TestHandler_ServesTheManifestAndCatalogues(t *testing.T) {
	m, err := manifest.New("https://github-app.example.com", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	tests := []struct {
		path   string
		status int
		key    string // a key the JSON body must have
	}{
		{"/manifest.json", http.StatusOK, "base_url"},
		{"/locales/en.json", http.StatusOK, "app.name"},
		{"/locales/xx.json", http.StatusNotFound, ""},
		{"/healthz", http.StatusNoContent, ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			res, err := http.Get(srv.URL + tt.path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", res.StatusCode, tt.status)
			}
			if tt.key == "" {
				return
			}
			var body map[string]any
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if _, ok := body[tt.key]; !ok {
				t.Errorf("body has no %q", tt.key)
			}
		})
	}
}
