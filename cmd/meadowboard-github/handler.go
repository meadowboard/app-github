package main

import (
	"net/http"

	"github.com/meadowboard/app-github/internal/manifest"
	"github.com/meadowboard/app-github/locales"
)

// newHandler serves what Meadowboard fetches from the app: the manifest at
// /manifest.json and the message catalogues at /locales/<locale>.json.
func newHandler(m *manifest.Manifest) (http.Handler, error) {
	body, err := m.JSON()
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(body)
	})
	mux.Handle("GET /locales/", http.StripPrefix("/locales/", http.FileServerFS(locales.FS)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return mux, nil
}
