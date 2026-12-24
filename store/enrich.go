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

// ---------------------------------------------------------------- price history

type NeedsHistory struct {
	ID       string
	PriceEUR *int
}

// ListNeedingHistory returns active ads that imot.bg marks as moved up or down
// and whose past prices we haven't read since, newest first.
func (s *Store) ListNeedingHistory(ctx context.Context, limit, maxAttempts int) ([]NeedsHistory, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, price_eur FROM listings
		WHERE trend IS NOT NULL AND history_read_at IS NULL AND status = 'active' AND history_attempts < $2
		ORDER BY posted_at DESC NULLS LAST, id
		LIMIT $1`, limit, maxAttempts)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[NeedsHistory])
}

// SaveHistory replaces what we observed ourselves with imot.bg's own history,
// which goes back to the day the ad was posted and has exact times.
func (s *Store) SaveHistory(ctx context.Context, id string, past []imot.PastPrice, at time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var price *int
	var posted *time.Time
	var observed time.Time // when we last recorded a price ourselves
	err = tx.QueryRow(ctx, `
		SELECT price_eur, posted_at, coalesce((SELECT max(observed_at) FROM price_history WHERE listing_id = id), last_seen_at)
		FROM listings WHERE id = $1 FOR UPDATE`, id).Scan(&price, &posted, &observed)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM price_history WHERE listing_id = $1`, id); err != nil {
		return err
	}
	for _, p := range historyPoints(past, posted, price, observed) {
		if _, err := tx.Exec(ctx, `INSERT INTO price_history (listing_id, observed_at, price_eur) VALUES ($1, $2, $3)`,
			id, p.At, p.PriceEUR); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE listings SET history_read_at = $2 WHERE id = $1`, id, at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// historyPoints gives every past price a distinct time, in order. The starting
// price gets the time the ad was posted. If imot.bg's list doesn't end at the
// price we have, ours is added at the end.
func historyPoints(past []imot.PastPrice, posted *time.Time, price *int, observed time.Time) []PricePoint {
	var out []PricePoint
	add := func(at time.Time, p *int) {
		if n := len(out); n > 0 && !at.After(out[n-1].At) {
			at = out[n-1].At.Add(time.Second) // times are only given to the minute
		}
		out = append(out, PricePoint{At: at, PriceEUR: p})
	}
	for i, p := range past {
		at := p.At
		if i == 0 {
			switch {
			case posted != nil && (len(past) == 1 || posted.Before(past[1].At)):
				at = *posted
			case len(past) > 1:
				at = past[1].At.Add(-time.Second)
			default:
				at = observed
			}
		}
		add(at, p.PriceEUR)
	}
	if n := len(out); n == 0 || !samePrice(out[n-1].PriceEUR, price) {
		add(observed, price)
	}
	return out
}

func samePrice(a, b *int) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// HistoryFailed records a failed attempt; after max attempts the ad is skipped
// until its price moves again.
func (s *Store) HistoryFailed(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE listings SET history_attempts = history_attempts + 1 WHERE id = $1`, id)
	return err
}

// PriceHistories returns the recorded prices of the given ads, oldest first.
func (s *Store) PriceHistories(ctx context.Context, ids []string) (map[string][]PricePoint, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT listing_id, observed_at, price_eur FROM price_history WHERE listing_id = ANY($1) ORDER BY observed_at`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]PricePoint{}
	for rows.Next() {
		var id string
		var p PricePoint
		if err := rows.Scan(&id, &p.At, &p.PriceEUR); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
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
