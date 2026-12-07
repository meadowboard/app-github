package github

import (
	"context"
	"log/slog"
	"time"
)

// Poller catches up on issue changes whose webhook deliveries were missed,
// for example while the app was down: every Interval it asks GitHub for the
// issues of each repository updated since the last round, and reports each
// one to Target. The Syncer only acts on real differences, so reporting an
// issue twice is harmless.
type Poller struct {
	Client       *Client
	Target       Target
	Repositories []string
	// Interval defaults to 10 minutes.
	Interval time.Duration
	// Lookback is how far before the start the first round looks. Defaults
	// to 24 hours.
	Lookback time.Duration
	Logger   *slog.Logger
	// Now defaults to time.Now.
	Now func() time.Time
}

// Run polls until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	interval := p.Interval
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	lookback := p.Lookback
	if lookback <= 0 {
		lookback = 24 * time.Hour
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	log := p.Logger
	if log == nil {
		log = slog.Default()
	}
	since := map[string]time.Time{}
	start := now().Add(-lookback)
	for _, r := range p.Repositories {
		since[r] = start
	}
	for {
		for _, repo := range p.Repositories {
			// A minute of overlap covers clock skew between GitHub and us.
			round := now().Add(-time.Minute)
			keys, err := p.Client.UpdatedIssues(ctx, repo, since[repo], 10)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.WarnContext(ctx, "github: polling for missed changes failed", "repository", repo, "error", err)
				continue
			}
			for _, key := range keys {
				if err := p.Target.IssueChanged(ctx, key); err != nil {
					if ctx.Err() != nil {
						return
					}
					log.ErrorContext(ctx, "github: issue change failed", "issue", key, "error", err)
				}
			}
			since[repo] = round
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
