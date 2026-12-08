// Package scheduler decides when each unit gets a quick or full sweep, runs
// it, and spends idle time on enrichment. Everything runs in one loop, one
// request at a time, so sweeps always come before enrichment.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/c0re-dump/property-crawler/catalog"
	"github.com/c0re-dump/property-crawler/crawler"
	"github.com/c0re-dump/property-crawler/enricher"
	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/store"
	"github.com/c0re-dump/property-crawler/tracker"
)

const (
	idleWait          = time.Minute      // nothing to do: check again after this
	blockedWait       = 30 * time.Minute // Cloudflare block: back off this long
	catalogRetryEvery = 6 * time.Hour    // how often to try refreshing the catalog
)

type Config struct {
	Location    *time.Location
	FullAt      []string // "HH:MM" local times
	QuickEvery  time.Duration
	RetryAfter  time.Duration // before retrying a failed full sweep
	EnrichBatch int           // 0 disables enrichment
}

type Scheduler struct {
	cfg      Config
	store    *store.Store
	crawler  *crawler.Crawler
	tracker  *tracker.Tracker
	enricher *enricher.Enricher
	client   *imot.Client
	log      *slog.Logger

	lastCatalogTry time.Time
}

func New(cfg Config, s *store.Store, c *crawler.Crawler, t *tracker.Tracker, e *enricher.Enricher, client *imot.Client, log *slog.Logger) *Scheduler {
	return &Scheduler{cfg: cfg, store: s, crawler: c, tracker: t, enricher: e, client: client, log: log}
}

// Run loops until ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	if n, err := s.store.FailInterruptedSweeps(ctx); err != nil {
		return err
	} else if n > 0 {
		s.log.Info("marked interrupted sweeps as failed", "count", n)
	}
	for {
		worked, err := s.step(ctx)
		if ctx.Err() != nil {
			return nil
		}
		wait := time.Duration(0)
		switch {
		case errors.Is(err, imot.ErrBlocked):
			s.log.Error("imot.bg is blocking us; backing off", "wait", blockedWait)
			wait = blockedWait
		case err != nil:
			s.log.Error("scheduler step failed", "err", err)
			wait = idleWait
		case !worked:
			wait = idleWait
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(wait):
			}
		}
	}
}

// step does one unit of work: one due sweep, a catalog refresh, or one
// enrichment batch. It reports whether it did anything.
func (s *Scheduler) step(ctx context.Context) (bool, error) {
	units, err := s.store.ActiveUnits(ctx)
	if err != nil {
		return false, err
	}
	now := time.Now()
	for _, u := range units {
		times, err := s.store.SweepTimes(ctx, u.ID)
		if err != nil {
			return false, err
		}
		if kind, ok := Due(now, times, s.cfg); ok {
			return true, s.RunSweep(ctx, u, kind)
		}
	}

	if time.Since(s.lastCatalogTry) > catalogRetryEvery {
		s.lastCatalogTry = time.Now()
		if _, err := catalog.EnsureFresh(ctx, s.client, s.store); err != nil {
			s.log.Warn("catalog refresh failed", "err", err)
		}
	}

	if s.enricher != nil && s.cfg.EnrichBatch > 0 {
		n, err := s.enricher.EnrichBatch(ctx, s.cfg.EnrichBatch)
		return n > 0, err
	}
	return false, nil
}

// RunSweep runs one sweep of a unit and records it.
func (s *Scheduler) RunSweep(ctx context.Context, u store.Unit, kind store.SweepKind) error {
	id, err := s.store.StartSweep(ctx, u.ID, kind)
	if err != nil {
		return err
	}
	start := time.Now()
	res, err := s.crawler.Sweep(ctx, u, kind)
	out := store.SweepOutcome{Pages: res.Pages, Expected: res.Expected, Seen: len(res.Cards)}

	if err == nil {
		out.Applied, err = s.tracker.Apply(ctx, u, id, kind, res)
	}
	switch {
	case err != nil:
		out.Status, out.Err = store.SweepFailed, err
	case res.Complete:
		out.Status = store.SweepComplete
	default:
		out.Status = store.SweepIncomplete
	}
	// record the outcome even if ctx was cancelled mid-sweep
	if ferr := s.store.FinishSweep(context.WithoutCancel(ctx), id, out); ferr != nil {
		return errors.Join(err, ferr)
	}

	s.log.Info("sweep finished", "unit", u.UnitKey, "kind", kind, "status", out.Status,
		"pages", out.Pages, "expected", out.Expected, "seen", out.Seen,
		"new", out.Applied.New, "price_changes", out.Applied.PriceChanges,
		"removed", out.Applied.Removed, "reappeared", out.Applied.Reappeared,
		"took", time.Since(start).Round(time.Second), "err", err)
	if err != nil {
		return fmt.Errorf("sweep %s %s: %w", kind, u.UnitKey, err)
	}
	return nil
}

// Due decides whether a unit needs a sweep now, and which kind.
//
//   - Full: if no complete full sweep started since the most recent scheduled
//     full time (or ever), unless a full sweep was attempted after that time
//     less than RetryAfter ago.
//   - Quick: if no sweep of any kind started within QuickEvery.
func Due(now time.Time, t store.SweepTimes, cfg Config) (store.SweepKind, bool) {
	if slot, ok := lastSlot(now, cfg.FullAt, cfg.Location); ok || t.LastFullComplete == nil {
		needFull := t.LastFullComplete == nil || t.LastFullComplete.Before(slot)
		retrying := t.LastFullAttempt != nil && (t.LastFullComplete == nil || t.LastFullAttempt.After(*t.LastFullComplete)) &&
			now.Sub(*t.LastFullAttempt) < cfg.RetryAfter
		if needFull && !retrying {
			return store.Full, true
		}
	}
	if t.LastAny == nil || now.Sub(*t.LastAny) >= cfg.QuickEvery {
		return store.Quick, true
	}
	return "", false
}

// lastSlot returns the most recent scheduled full-sweep time at or before now.
func lastSlot(now time.Time, at []string, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	var best time.Time
	found := false
	for _, hhmm := range at {
		var h, m int
		if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil {
			continue
		}
		for _, dayOffset := range []int{0, -1} {
			d := local.AddDate(0, 0, dayOffset)
			slot := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, loc)
			if !slot.After(now) && (!found || slot.After(best)) {
				best, found = slot, true
			}
		}
	}
	return best, found
}
