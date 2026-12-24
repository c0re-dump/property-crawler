package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/c0re-dump/property-crawler/imot"
)

type ToEnrich struct {
	ID  string
	URL string
}

// ListToEnrich returns active ads whose details are missing or stale,
// newest first, skipping ads that already failed maxAttempts times.
func (s *Store) ListToEnrich(ctx context.Context, limit, maxAttempts int) ([]ToEnrich, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, url FROM listings
		WHERE enriched_at IS NULL AND status = 'active' AND enrich_attempts < $2
		ORDER BY first_seen_at DESC
		LIMIT $1`, limit, maxAttempts)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ToEnrich, error) {
		var t ToEnrich
		err := r.Scan(&t.ID, &t.URL)
		return t, err
	})
}

// SaveDetails stores what the ad page added. Price stays owned by the sweeps.
func (s *Store) SaveDetails(ctx context.Context, id string, d *imot.AdDetails, at time.Time) error {
	params, err := json.Marshal(map[string]any{
		"params": d.Params, "street": d.Street, "vat_note": d.VATNote, "price_text": d.PriceText,
	})
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE listings SET
			build_type = $2, gas = $3, features = $4, description = $5, photos = $6,
			published_at = $7, edited_at = $8, views = $9, private_seller = $10, details = $11,
			-- the search card is the main source for these; only fill gaps
			construction_status = COALESCE(construction_status, $12),
			year_built = COALESCE(year_built, $13),
			heating = COALESCE(heating, CASE WHEN $14::boolean THEN 'tec' END),
			street = COALESCE(street, $16),
			enriched_at = $15, enrich_error = NULL
		WHERE id = $1`,
		id, nullIfEmpty(d.BuildType), d.Gas, d.Features, nullIfEmpty(d.Description), d.Photos,
		d.PublishedAt, d.EditedAt, d.Views, d.Private, params,
		nullIfEmpty(string(d.Construction)), d.YearBuilt, d.TEC != nil && *d.TEC, at, nullIfEmpty(d.Street))
	return err
}

// EnrichFailed records a failed attempt; after max attempts the ad is skipped.
func (s *Store) EnrichFailed(ctx context.Context, id string, cause error) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE listings SET enrich_attempts = enrich_attempts + 1, enrich_error = $2 WHERE id = $1`,
		id, cause.Error())
	return err
}

// ---------------------------------------------------------------- catalog

// ReplaceCatalog stores the full list of valid search paths.
func (s *Store) ReplaceCatalog(ctx context.Context, paths []string, at time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM catalog_paths`); err != nil {
		return err
	}
	rows := make([][]any, len(paths))
	for i, p := range paths {
		rows[i] = []any{p, at}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"catalog_paths"}, []string{"path", "fetched_at"},
		pgx.CopyFromRows(rows)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CatalogFetchedAt returns when the catalog was last refreshed (nil = never).
func (s *Store) CatalogFetchedAt(ctx context.Context) (*time.Time, error) {
	var t *time.Time
	err := s.pool.QueryRow(ctx, `SELECT max(fetched_at) FROM catalog_paths`).Scan(&t)
	return t, err
}

// MissingFromCatalog returns the given paths that are not in the catalog.
func (s *Store) MissingFromCatalog(ctx context.Context, paths []string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p FROM unnest($1::text[]) AS p
		WHERE NOT EXISTS (SELECT 1 FROM catalog_paths c WHERE c.path = p)`, paths)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
