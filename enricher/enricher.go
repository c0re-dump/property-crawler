// Package enricher fills in what only an ad's own page has (build type,
// features, full description, photos, publish date) for ads that lack it.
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

// EnrichBatch fetches up to n ad pages and stores their details. It returns how
// many ads it tried. A Cloudflare block stops the batch and is returned.
func (e *Enricher) EnrichBatch(ctx context.Context, n int) (int, error) {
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
