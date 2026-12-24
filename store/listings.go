package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/c0re-dump/property-crawler/imot"
)

// ListingState is the little the tracker needs to know about an ad it has seen before.
type ListingState struct {
	UnitID   int64
	PriceEUR *int
	Status   string // "active" or "removed"
}

// ListingStates returns the stored state of the given ad IDs (missing IDs are new ads).
func (s *Store) ListingStates(ctx context.Context, ids []string) (map[string]ListingState, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, unit_id, price_eur, status FROM listings WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]ListingState, len(ids))
	for rows.Next() {
		var id string
		var st ListingState
		if err := rows.Scan(&id, &st.UnitID, &st.PriceEUR, &st.Status); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

// Changes is everything one sweep changes, decided by the tracker and written
// here in a single transaction.
type Changes struct {
	UnitID  int64
	SweepID int64
	At      time.Time

	New          []imot.Card   // never seen before
	Seen         []imot.Card   // seen before; card fields are refreshed
	PriceChanges []PriceChange // subset of Seen whose price differs
	Reappeared   []string      // subset of Seen that were marked removed

	// CheckRemovals is set for a complete full sweep: the unit's active ads not
	// in New/Seen get one more "missed" mark, and are marked removed once they
	// have been missed by RemoveAfter complete full sweeps in a row.
	CheckRemovals bool
	RemoveAfter   int
	// PricedOnly: the sweep could only see ads with a euro price (unit over the
	// result cap, read in price ranges), so ads without one are not counted as missed.
	PricedOnly bool
}

type PriceChange struct {
	ID       string
	Old, New *int
}

// Applied counts what ApplyChanges did.
type Applied struct {
	New, PriceChanges, Removed, Reappeared int
}

func (s *Store) ApplyChanges(ctx context.Context, c Changes) (Applied, error) {
	var a Applied
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return a, err
	}
	defer tx.Rollback(ctx)

	event := func(kind, id string, oldP, newP *int) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO events (at, kind, listing_id, unit_id, sweep_id, old_price, new_price)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, c.At, kind, id, c.UnitID, c.SweepID, oldP, newP)
		return err
	}
	price := func(id string, p *int) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO price_history (listing_id, observed_at, price_eur, sweep_id)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, id, c.At, p, c.SweepID)
		return err
	}

	for _, card := range c.New {
		args := append([]any{card.ID, c.UnitID, c.At}, cardArgs(card)...)
		if _, err := tx.Exec(ctx, `
			INSERT INTO listings (id, unit_id, first_seen_at, last_seen_at,
				url, title, location, price_eur, price_text, area_m2, floor, floors_total,
				year_built, construction_status, heating, tier, trend, agency, photo_count, street)
			VALUES ($1, $2, $3, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)`,
			args...); err != nil {
			return a, err
		}
		if err := price(card.ID, card.PriceEUR); err != nil {
			return a, err
		}
		if err := event("new", card.ID, nil, card.PriceEUR); err != nil {
			return a, err
		}
		a.New++
	}

	for _, card := range c.Seen {
		args := append([]any{card.ID, c.UnitID, c.At}, cardArgs(card)...)
		if _, err := tx.Exec(ctx, `
			UPDATE listings SET unit_id = $2, last_seen_at = $3, missed_full_sweeps = 0,
				status = 'active', removed_at = NULL,
				url = $4, title = $5, location = $6, price_eur = $7, price_text = $8, area_m2 = $9,
				floor = $10, floors_total = $11,
				-- the card doesn't always state these; keep what the ad page told us
				year_built = COALESCE($12, year_built), construction_status = COALESCE($13, construction_status),
				heating = COALESCE($14, heating), street = COALESCE($19, street),
				-- a changed marker means the price moved, even if it's back where we last saw it
				history_read_at = CASE WHEN trend IS DISTINCT FROM $16 THEN NULL ELSE history_read_at END,
				history_attempts = CASE WHEN trend IS DISTINCT FROM $16 THEN 0 ELSE history_attempts END,
				tier = $15, trend = $16, agency = $17, photo_count = $18
			WHERE id = $1`, args...); err != nil {
			return a, err
		}
	}

	for _, id := range c.Reappeared {
		if err := event("reappeared", id, nil, nil); err != nil {
			return a, err
		}
		a.Reappeared++
	}

	for _, pc := range c.PriceChanges {
		if err := price(pc.ID, pc.New); err != nil {
			return a, err
		}
		if err := event("price_change", pc.ID, pc.Old, pc.New); err != nil {
			return a, err
		}
		// the agency may have edited the text too: fetch the ad page again
		if _, err := tx.Exec(ctx, `UPDATE listings SET enriched_at = NULL, enrich_attempts = 0,
				history_read_at = NULL, history_attempts = 0 WHERE id = $1`, pc.ID); err != nil {
			return a, err
		}
		a.PriceChanges++
	}

	if c.CheckRemovals {
		seen := make([]string, 0, len(c.New)+len(c.Seen))
		for _, card := range c.New {
			seen = append(seen, card.ID)
		}
		for _, card := range c.Seen {
			seen = append(seen, card.ID)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE listings SET missed_full_sweeps = missed_full_sweeps + 1
			WHERE unit_id = $1 AND status = 'active' AND NOT (id = ANY($2))
			  AND (NOT $3 OR price_eur IS NOT NULL)`, c.UnitID, seen, c.PricedOnly); err != nil {
			return a, err
		}
		rows, err := tx.Query(ctx, `
			UPDATE listings SET status = 'removed', removed_at = $3
			WHERE unit_id = $1 AND status = 'active' AND missed_full_sweeps >= $2
			RETURNING id, price_eur`, c.UnitID, c.RemoveAfter, c.At)
		if err != nil {
			return a, err
		}
		type gone struct {
			id    string
			price *int
		}
		removed, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (gone, error) {
			var g gone
			err := r.Scan(&g.id, &g.price)
			return g, err
		})
		if err != nil {
			return a, err
		}
		for _, g := range removed {
			if err := event("removed", g.id, g.price, nil); err != nil {
				return a, err
			}
			a.Removed++
		}
	}

	return a, tx.Commit(ctx)
}

// cardArgs returns the card columns in the order used by ApplyChanges ($4..$19).
func cardArgs(c imot.Card) []any {
	return []any{
		c.URL, c.Title, c.Location, c.PriceEUR, c.PriceText, c.AreaM2, c.Floor, c.FloorsTotal,
		c.YearBuilt, nullIfEmpty(string(c.Construction)), nullIfEmpty(string(c.Heating)),
		string(c.Tier), nullIfEmpty(c.Trend), nullIfEmpty(c.Agency), c.PhotoCount,
		nullIfEmpty(c.Street),
	}
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
