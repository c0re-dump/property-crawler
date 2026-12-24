// Package enricher fills in what only an ad's own page has (build type,
// features, full description, photos, publish date) for ads that lack it, and
// the past prices of ads whose price has moved.
package enricher

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/store"
)

type AdFetcher interface {
	Ad(ctx context.Context, url string) (*imot.AdDetails, error)
	PriceHistory(ctx context.Context, id string, current *int) ([]imot.PastPrice, error)
}

type Enricher struct {
	imot        AdFetcher
	store       *store.Store
	maxAttempts int
	log         *slog.Logger
}

func New(f AdFetcher, s *store.Store, maxAttempts int, log *slog.Logger) *Enricher {
	return &Enricher{imot: f, store: s, maxAttempts: maxAttempts, log: log}
}

// EnrichBatch makes up to n requests: first for missing price histories, then
// for ad pages. It returns how many ads it tried. A Cloudflare block stops the
// batch and is returned.
func (e *Enricher) EnrichBatch(ctx context.Context, n int) (int, error) {
	done, err := e.readHistories(ctx, n)
	if err != nil || done >= n {
		return done, err
	}
	pages, err := e.readPages(ctx, n-done)
	return done + pages, err
}

func (e *Enricher) readHistories(ctx context.Context, n int) (int, error) {
	todo, err := e.store.ListNeedingHistory(ctx, n, e.maxAttempts)
	if err != nil {
		return 0, err
	}
	for i, ad := range todo {
		past, err := e.imot.PriceHistory(ctx, ad.ID, ad.PriceEUR)
		switch {
		case err == nil:
			if err := e.store.SaveHistory(ctx, ad.ID, past, time.Now()); err != nil {
				return i, err
			}
			e.log.Debug("read price history", "id", ad.ID, "changes", len(past)-1)
		case errors.Is(err, imot.ErrBlocked), ctx.Err() != nil:
			return i, err
		default:
			e.log.Warn("could not read price history", "id", ad.ID, "err", err)
			if err := e.store.HistoryFailed(ctx, ad.ID); err != nil {
				return i, err
			}
		}
	}
	return len(todo), nil
}

func (e *Enricher) readPages(ctx context.Context, n int) (int, error) {
	todo, err := e.store.ListToEnrich(ctx, n, e.maxAttempts)
	if err != nil {
		return 0, err
	}
	for i, ad := range todo {
		d, err := e.imot.Ad(ctx, ad.URL)
		switch {
		case err == nil:
			if err := e.store.SaveDetails(ctx, ad.ID, d, time.Now()); err != nil {
				return i, err
			}
			e.log.Debug("enriched ad", "id", ad.ID, "features", len(d.Features), "photos", len(d.Photos))
		case errors.Is(err, imot.ErrBlocked), ctx.Err() != nil:
			return i, err
		default:
			// Gone or unparseable: note it and move on. After maxAttempts the ad
			// is skipped; if it was taken down, the next full sweeps will notice.
			e.log.Warn("could not enrich ad", "id", ad.ID, "err", err)
			if err := e.store.EnrichFailed(ctx, ad.ID, err); err != nil {
				return i, err
			}
		}
	}
	return len(todo), nil
}
