// Command meadowboard-github runs the Meadowboard GitHub app: it serves the
// app manifest and, once the app is installed and configured, keeps items
// and GitHub issues in sync. See README.md for the configuration.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/meadowboard/sdk-go/apptools"
	"github.com/meadowboard/sdk-go/extsync"
	"github.com/meadowboard/sdk-go/meadowboard"
	"github.com/meadowboard/sdk-go/oauth"

	"github.com/meadowboard/sdk-go/webhooks"

	"github.com/meadowboard/app-github/internal/config"
	"github.com/meadowboard/app-github/internal/github"
	"github.com/meadowboard/app-github/internal/manifest"
	"github.com/meadowboard/app-github/internal/messages"
	"github.com/meadowboard/app-github/internal/panel"
	"github.com/meadowboard/app-github/internal/store"
	"github.com/meadowboard/app-github/internal/tools"
	"github.com/meadowboard/sdk-go/devlinks"
)

// version is set at build time with -ldflags "-X main.version=…".
var version = "0.0.0-dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	m, err := manifest.New(cfg.BaseURL, version)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var post map[string]http.Handler
	errc := make(chan error, 2)
	if cfg.Sync == nil {
		log.Info("not syncing: set MEADOWBOARD_CLIENT_ID and the rest of the sync settings after installing the app")
	} else {
		syncer, handlers, closeStore, err := setUp(ctx, cfg, log)
		if err != nil {
			return err
		}
		defer closeStore()
		post = handlers
		go func() {
			if err := syncer.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errc <- fmt.Errorf("sync: %w", err)
			}
		}()
	}

	h, err := newHandler(m, post)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Addr, "version", version, "syncing", cfg.Sync != nil)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func setUp(ctx context.Context, cfg *config.Config, log *slog.Logger) (*extsync.Syncer, map[string]http.Handler, func(), error) {
	s := cfg.Sync
	st, err := store.Open(ctx, s.DatabaseURL)
	if err != nil {
		return nil, nil, nil, err
	}
	api := s.MeadowboardURL + "/v1"
	cc, err := oauth.ClientCredentials(api, s.ClientID, s.ClientSecret)
	if err != nil {
		st.Close()
		return nil, nil, nil, err
	}
	userAgent := meadowboard.WithUserAgent("meadowboard-github/" + version + " " + meadowboard.DefaultUserAgent)
	client, err := meadowboard.New(api,
		meadowboard.WithTokenSource(oauth.TokenSource(cc.TokenSource(context.WithoutCancel(ctx)))),
		userAgent,
	)
	if err != nil {
		st.Close()
		return nil, nil, nil, err
	}
	msgs, err := messages.New(cfg.Locale)
	if err != nil {
		st.Close()
		return nil, nil, nil, err
	}
	gh := &github.Client{BaseURL: s.GitHubAPIURL, Token: s.GitHubToken, UserAgent: "meadowboard-github/" + version}

	var routes []extsync.Route
	for _, r := range s.Routes {
		routes = append(routes, extsync.Route{
			ProjectID:    r.ProjectID,
			Container:    r.Repository,
			ImportIssues: r.ImportIssues,
			CreateIssues: r.CreateIssues,
		})
	}
	syncer := &extsync.Syncer{
		Client:        client,
		Tracker:       gh,
		Store:         st,
		Messages:      msgs,
		Routes:        routes,
		App:           manifest.ID,
		IssueField:    manifest.FieldIssue,
		IssueURLField: manifest.FieldIssueURL,
		Logger:        log,
	}

	// The app's own GitHub login, to recognise its comments in webhooks.
	var login atomic.Value
	login.Store("")
	go func() {
		for {
			l, err := gh.Login(ctx)
			if err == nil {
				login.Store(l)
				return
			}
			log.Warn("github: couldn't read the token's login, retrying", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	linker := &devlinks.Linker{Client: client, Store: st, Messages: msgs, Logger: log}
	wh := &github.Webhook{
		Secret: s.WebhookSecret,
		Target: syncer,
		Links:  linker,
		Self:   func() string { return login.Load().(string) },
		Logger: log,
	}
	wh.Start(ctx)

	verifier, err := webhooks.NewVerifier(s.SigningSecret)
	if err != nil {
		st.Close()
		return nil, nil, nil, fmt.Errorf("MEADOWBOARD_SIGNING_SECRET: %w", err)
	}
	panelHandler := &panel.Handler{Verifier: verifier, Links: st, Messages: catalogues(cfg.Locale), Logger: log}

	toolHandler := &apptools.Handler{
		Verifier: verifier,
		BaseURL:  api,
		Options:  []meadowboard.Option{userAgent},
		Tools: (&tools.Tools{
			Links: st, Issues: syncer, PullRequests: linker, GitHub: gh, Routes: routes, Messages: msgs,
		}).All(),
		FailedMessage: msgs.Format("tools.error.failed", nil),
		Logger:        log,
	}

	var repos []string
	for _, r := range s.Routes {
		repos = append(repos, r.Repository)
	}
	go (&github.Poller{Client: gh, Target: syncer, Repositories: repos, Logger: log}).Run(ctx)
	return syncer, map[string]http.Handler{
		"/hooks/github":        wh,
		manifest.ItemPanelPath: panelHandler,
		manifest.ToolsPath:     toolHandler,
	}, st.Close, nil
}

// catalogues returns the messages of a locale, loading each once, and those
// of fallback for a locale without a catalogue.
func catalogues(fallback string) func(locale string) *messages.Messages {
	var mu sync.Mutex
	cache := map[string]*messages.Messages{}
	return func(locale string) *messages.Messages {
		mu.Lock()
		defer mu.Unlock()
		if m, ok := cache[locale]; ok {
			return m
		}
		m, err := messages.New(locale)
		if err != nil {
			m, _ = messages.New(fallback)
		}
		cache[locale] = m
		return m
	}
}
