package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Listing is an ad as returned by the API.
type Listing struct {
	ID             string     `json:"id"`
	UnitID         int64      `json:"unit_id"`
	URL            string     `json:"url"`
	Title          string     `json:"title"`
	Location       string     `json:"location"`
	Street         *string    `json:"street"`
	PriceEUR       *int       `json:"price_eur"`
	PriceText      string     `json:"price_text"`
	AreaM2         *float64   `json:"area_m2"`
	PricePerM2     *float64   `json:"price_per_m2"`
	Floor          *int       `json:"floor"`
	FloorsTotal    *int       `json:"floors_total"`
	YearBuilt      *int       `json:"year_built"`
	Construction   *string    `json:"construction_status"`
	Heating        *string    `json:"heating"`
	Tier           string     `json:"tier"`
	Trend          *string    `json:"trend"`
	Agency         *string    `json:"agency"`
	PhotoCount     *int       `json:"photo_count"`
	Status         string     `json:"status"`
	FirstSeenAt    time.Time  `json:"first_seen_at"`
	LastSeenAt     time.Time  `json:"last_seen_at"`
	RemovedAt      *time.Time `json:"removed_at"`
	BuildType      *string    `json:"build_type"`
	Gas            *bool      `json:"gas"`
	Features       []string   `json:"features"`
	Photos         []string   `json:"photos,omitempty"`
	Description    *string    `json:"description,omitempty"`
	PublishedAt    *time.Time `json:"published_at"`
	EditedAt       *time.Time `json:"edited_at"`
	Views          *int       `json:"views"`
	Private        *bool      `json:"private_seller"`
	EnrichedAt     *time.Time `json:"enriched_at"`
	PostedAt       *time.Time `json:"posted_at"`      // from the ad ID
	PrevPrice      *int       `json:"previous_price"` // price before the last change, if known
	FirstPrice     *int       `json:"first_price"`    // earliest price we know of
	PriceMove      *string    `json:"price_move"`     // last change: "UP" or "DOWN"
	FavouritedAt   *time.Time `json:"favourited_at"`
	PriceChangedAt *time.Time `json:"price_changed_at"` // when it last changed, if known
	Match          *Match     `json:"match,omitempty"`  // where the description contains the searched text
}

// priceMove is the direction of the last price change: from the recorded prices,
// or from imot.bg's marker until its price history has been read. The marker alone
// isn't reliable: it can say "down" when the history shows the same price again.
const priceMove = `CASE WHEN previous_price IS NULL THEN (CASE WHEN history_read_at IS NULL THEN trend END) WHEN price_eur < previous_price THEN 'DOWN' ELSE 'UP' END`

const listingCols = `id, unit_id, url, title, location, street, price_eur, price_text, area_m2::float8, price_per_m2::float8,
	floor, floors_total, year_built, construction_status, heating, tier, trend, agency, photo_count,
	status, first_seen_at, last_seen_at, removed_at, build_type, gas, features, published_at, edited_at,
	views, private_seller, enriched_at, posted_at,
	favourited_at, previous_price, first_price, price_changed_at, 
	` + priceMove

// listingFrom adds to every ad its last different price, its first one, and when
// it changed from the last different price to the current one.
const listingFrom = `listings LEFT JOIN LATERAL (
	SELECT p.previous_price, p.first_price,
	       (SELECT min(ph.observed_at) FROM price_history ph
	        WHERE ph.listing_id = listings.id AND ph.price_eur IS NOT NULL AND ph.observed_at > p.previous_at) AS price_changed_at
	FROM (
		SELECT (array_agg(ph.price_eur ORDER BY ph.observed_at DESC) FILTER (WHERE ph.price_eur <> listings.price_eur))[1] AS previous_price,
		       max(ph.observed_at) FILTER (WHERE ph.price_eur <> listings.price_eur) AS previous_at,
		       (array_agg(ph.price_eur ORDER BY ph.observed_at) FILTER (WHERE ph.price_eur IS NOT NULL))[1] AS first_price
		FROM price_history ph WHERE ph.listing_id = listings.id) p) moves ON true`

func scanListing(r pgx.Row, extra ...any) (Listing, error) {
	var l Listing
	dest := []any{&l.ID, &l.UnitID, &l.URL, &l.Title, &l.Location, &l.Street, &l.PriceEUR, &l.PriceText, &l.AreaM2, &l.PricePerM2,
		&l.Floor, &l.FloorsTotal, &l.YearBuilt, &l.Construction, &l.Heating, &l.Tier, &l.Trend, &l.Agency, &l.PhotoCount,
		&l.Status, &l.FirstSeenAt, &l.LastSeenAt, &l.RemovedAt, &l.BuildType, &l.Gas, &l.Features, &l.PublishedAt, &l.EditedAt,
		&l.Views, &l.Private, &l.EnrichedAt, &l.PostedAt, &l.FavouritedAt, &l.PrevPrice, &l.FirstPrice, &l.PriceChangedAt, &l.PriceMove}
	err := r.Scan(append(dest, extra...)...)
	return l, err
}

// ListingFilter is a search over stored ads. Nil/empty fields don't filter.
type ListingFilter struct {
	UnitIDs           []int64
	Status            string // "active" (default), "removed", "all"
	MinPrice          *int
	MaxPrice          *int
	MinPPM2           *float64
	MaxPPM2           *float64
	MinArea           *float64
	MaxArea           *float64
	MinFloor          *int
	MaxFloor          *int
	Favourites        bool // only favourites
	NotTopFloor       bool
	MinYear           *int
	MaxYear           *int
	Construction      string   // "built" / "under_construction"
	Heating           string   // "tec" / "local"
	BuildTypes        []string // any of, e.g. {"Тухла"}
	Features          []string // all of, e.g. {"Асансьор", "С паркинг"}
	Private           *bool
	Streets           []string   // any of, e.g. {"бул. Витоша"}
	PriceChangedSince *time.Time // price last changed at or after
	PriceMove         string     // "down" / "up": direction of the last price change
	Text              string     // every word must appear in the street or description
	Tiers             []string
	SeenSince         *time.Time // first seen at or after
	PostedSince       *time.Time // posted on imot.bg at or after
	Sort              string     // see SortOptions
	Limit             int
	Offset            int
}

// SortOptions maps the API's sort values to SQL. "-" means descending.
var SortOptions = map[string]string{
	"price":       "price_eur ASC NULLS LAST",
	"-price":      "price_eur DESC NULLS LAST",
	"ppm2":        "price_per_m2 ASC NULLS LAST",
	"-ppm2":       "price_per_m2 DESC NULLS LAST",
	"area":        "area_m2 ASC NULLS LAST",
	"-area":       "area_m2 DESC NULLS LAST",
	"floor":       "floor ASC NULLS LAST",
	"-floor":      "floor DESC NULLS LAST",
	"year":        "year_built ASC NULLS LAST",
	"-year":       "year_built DESC NULLS LAST",
	"first_seen":  "first_seen_at ASC",
	"-first_seen": "first_seen_at DESC",
	// size of the last price change: biggest drop first, or biggest rise first
	"change":     "(price_eur - previous_price)::float8 / NULLIF(previous_price, 0) ASC NULLS LAST",
	"-change":    "(price_eur - previous_price)::float8 / NULLIF(previous_price, 0) DESC NULLS LAST",
	"posted":     "posted_at ASC NULLS LAST",
	"-posted":    "posted_at DESC NULLS LAST",
	"published":  "published_at ASC NULLS LAST",
	"-published": "published_at DESC NULLS LAST",
}

// SearchListings returns one page of matching ads and the total number of matches.
func (s *Store) SearchListings(ctx context.Context, f ListingFilter) ([]Listing, int, error) {
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}

	switch f.Status {
	case "", "active":
		where = append(where, "status = 'active'")
	case "removed":
		where = append(where, "status = 'removed'")
	case "all":
	default:
		return nil, 0, fmt.Errorf("unknown status %q", f.Status)
	}
	if len(f.UnitIDs) > 0 {
		add("unit_id = ANY(?)", f.UnitIDs)
	}
	if f.MinPrice != nil {
		add("price_eur >= ?", *f.MinPrice)
	}
	if f.MaxPrice != nil {
		add("price_eur <= ?", *f.MaxPrice)
	}
	if f.MinPPM2 != nil {
		add("price_per_m2 >= ?", *f.MinPPM2)
	}
	if f.MaxPPM2 != nil {
		add("price_per_m2 <= ?", *f.MaxPPM2)
	}
	if f.MinArea != nil {
		add("area_m2 >= ?", *f.MinArea)
	}
	if f.MaxArea != nil {
		add("area_m2 <= ?", *f.MaxArea)
	}
	if f.MinFloor != nil {
		add("floor >= ?", *f.MinFloor)
	}
	if f.MaxFloor != nil {
		add("floor <= ?", *f.MaxFloor)
	}
	if f.Favourites {
		where = append(where, "favourited_at IS NOT NULL")
	}
	if f.NotTopFloor {
		where = append(where, "floor < floors_total")
	}
	if f.MinYear != nil {
		add("year_built >= ?", *f.MinYear)
	}
	if f.MaxYear != nil {
		add("year_built <= ?", *f.MaxYear)
	}
	if f.Construction != "" {
		add("construction_status = ?", f.Construction)
	}
	if f.Heating != "" {
		add("heating = ?", f.Heating)
	}
	if len(f.BuildTypes) > 0 {
		add("build_type = ANY(?)", f.BuildTypes)
	}
	if len(f.Features) > 0 {
		add("features @> ?", f.Features)
	}
	if f.Private != nil {
		add("private_seller = ?", *f.Private)
	}
	if f.PriceChangedSince != nil {
		add("price_changed_at >= ?", *f.PriceChangedSince)
	}
	switch f.PriceMove {
	case "":
	case "down", "up":
		add(priceMove+" = ?", strings.ToUpper(f.PriceMove))
	default:
		return nil, 0, fmt.Errorf("unknown price move %q", f.PriceMove)
	}
	if len(f.Streets) > 0 {
		add("street = ANY(?)", f.Streets)
	}
	for _, word := range strings.Fields(f.Text) {
		add("concat_ws(' ', street, description) ILIKE ?", "%"+likeEscaper.Replace(word)+"%")
	}
	if len(f.Tiers) > 0 {
		add("tier = ANY(?)", f.Tiers)
	}
	if f.SeenSince != nil {
		add("first_seen_at >= ?", *f.SeenSince)
	}
	if f.PostedSince != nil {
		add("posted_at >= ?", *f.PostedSince)
	}

	order, ok := SortOptions[f.Sort]
	if f.Sort == "" {
		order, ok = SortOptions["-first_seen"], true
	}
	if !ok {
		return nil, 0, fmt.Errorf("unknown sort %q", f.Sort)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 50
	}
	cond := "TRUE"
	if len(where) > 0 {
		cond = strings.Join(where, " AND ")
	}

	var total int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM "+listingFrom+" WHERE "+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, f.Limit, f.Offset)
	q := fmt.Sprintf("SELECT %s, description FROM %s WHERE %s ORDER BY %s, id LIMIT $%d OFFSET $%d",
		listingCols, listingFrom, cond, order, len(args)-1, len(args))
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Listing, error) {
		var desc *string
		l, err := scanListing(r, &desc)
		if desc != nil && f.Text != "" {
			l.Match = findMatch(*desc, f.Text)
		}
		return l, err
	})
	return list, total, err
}

// FilterOptions is what a search form can offer, based on the active ads.
type FilterOptions struct {
	Streets    []StreetCount // by name
	BuildTypes []string      // most common first
	Features   []string      // most common first
	NoDetails  int           // ads whose own page hasn't been read yet, so the two above are unknown
}

type StreetCount struct {
	Street string
	Ads    int
}

func (s *Store) FilterOptions(ctx context.Context) (FilterOptions, error) {
	var o FilterOptions
	err := s.pool.QueryRow(ctx, `
		SELECT
			ARRAY(SELECT build_type FROM listings WHERE status = 'active' AND build_type IS NOT NULL
			      GROUP BY 1 ORDER BY count(*) DESC, 1),
			ARRAY(SELECT f FROM listings, unnest(features) f WHERE status = 'active'
			      GROUP BY 1 ORDER BY count(*) DESC, 1),
			-- an ad waiting to be re-read after a price change still has its old details
			(SELECT count(*) FROM listings WHERE status = 'active' AND enriched_at IS NULL AND details IS NULL)`).
		Scan(&o.BuildTypes, &o.Features, &o.NoDetails)
	if err != nil {
		return o, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT street, count(*) FROM listings WHERE status = 'active' AND street IS NOT NULL GROUP BY 1 ORDER BY 1`)
	if err != nil {
		return o, err
	}
	o.Streets, err = pgx.CollectRows(rows, pgx.RowToStructByPos[StreetCount])
	return o, err
}

// SetFavourite marks or unmarks an ad. It reports whether the ad exists.
func (s *Store) SetFavourite(ctx context.Context, id string, on bool) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE listings SET favourited_at = CASE WHEN $2 THEN coalesce(favourited_at, now()) END WHERE id = $1`, id, on)
	return tag.RowsAffected() > 0, err
}

type PricePoint struct {
	At       time.Time `json:"at"`
	PriceEUR *int      `json:"price_eur"`
}

type Event struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	ListingID string    `json:"listing_id"`
	UnitID    *int64    `json:"unit_id"`
	OldPrice  *int      `json:"old_price"`
	NewPrice  *int      `json:"new_price"`
	Title     string    `json:"title"`
	Location  string    `json:"location"`
	URL       string    `json:"url"`
}

// ListingDetail is one ad with its full description, photos, price history and events.
type ListingDetail struct {
	Listing
	PriceHistory []PricePoint `json:"price_history"`
	Events       []Event      `json:"events"`
}

// GetListing returns one ad, or nil if it doesn't exist.
func (s *Store) GetListing(ctx context.Context, id string) (*ListingDetail, error) {
	var photos []string
	var desc *string
	l, err := scanListing(s.pool.QueryRow(ctx,
		"SELECT "+listingCols+", photos, description FROM "+listingFrom+" WHERE id = $1", id), &photos, &desc)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l.Photos, l.Description = photos, desc
	d := ListingDetail{Listing: l}

	rows, err := s.pool.Query(ctx,
		`SELECT observed_at, price_eur FROM price_history WHERE listing_id = $1 ORDER BY observed_at`, id)
	if err != nil {
		return nil, err
	}
	if d.PriceHistory, err = pgx.CollectRows(rows, pgx.RowToStructByPos[PricePoint]); err != nil {
		return nil, err
	}
	d.Events, err = s.Events(ctx, EventFilter{ListingID: id, Limit: 500})
	return &d, err
}

type EventFilter struct {
	UnitID    *int64
	ListingID string
	Kinds     []string
	Since     *time.Time
	Limit     int
}

// Events returns change events, newest first.
func (s *Store) Events(ctx context.Context, f EventFilter) ([]Event, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT e.id, e.at, e.kind, e.listing_id, e.unit_id, e.old_price, e.new_price, l.title, l.location, l.url
		FROM events e JOIN listings l ON l.id = e.listing_id
		WHERE ($1::bigint IS NULL OR e.unit_id = $1)
		  AND ($2 = '' OR e.listing_id = $2)
		  AND (coalesce(cardinality($3::text[]), 0) = 0 OR e.kind = ANY($3))
		  AND ($4::timestamptz IS NULL OR e.at >= $4)
		ORDER BY e.at DESC, e.id DESC
		LIMIT $5`, f.UnitID, f.ListingID, f.Kinds, f.Since, f.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
}

// UnitOverview is a unit with counts and its latest sweeps, for the API.
type UnitOverview struct {
	ID            int64      `json:"id"`
	Deal          string     `json:"deal"`
	Region        string     `json:"region"`
	Neighbourhood string     `json:"neighbourhood"`
	Type          string     `json:"type"`
	Active        bool       `json:"active"`
	ActiveAds     int        `json:"active_ads"`
	RemovedAds    int        `json:"removed_ads"`
	NotEnriched   int        `json:"not_enriched"`
	LastFull      *SweepInfo `json:"last_full_sweep"`
	LastQuick     *SweepInfo `json:"last_quick_sweep"`
}

type SweepInfo struct {
	ID         int64      `json:"id"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Pages      int        `json:"pages"`
	Expected   *int       `json:"expected"`
	Seen       int        `json:"seen"`
	New        int        `json:"new"`
	Changes    int        `json:"price_changes"`
	Removed    int        `json:"removed"`
	Error      *string    `json:"error"`
}

func (s *Store) Units(ctx context.Context) ([]UnitOverview, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.deal, u.region, u.neighbourhood, u.prop_type, u.active,
			count(l.id) FILTER (WHERE l.status = 'active'),
			count(l.id) FILTER (WHERE l.status = 'removed'),
			count(l.id) FILTER (WHERE l.status = 'active' AND l.enriched_at IS NULL)
		FROM units u LEFT JOIN listings l ON l.unit_id = u.id
		GROUP BY u.id ORDER BY u.id`)
	if err != nil {
		return nil, err
	}
	units, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnitOverview, error) {
		var u UnitOverview
		err := r.Scan(&u.ID, &u.Deal, &u.Region, &u.Neighbourhood, &u.Type, &u.Active,
			&u.ActiveAds, &u.RemovedAds, &u.NotEnriched)
		return u, err
	})
	if err != nil {
		return nil, err
	}
	for i := range units {
		if units[i].LastFull, err = s.lastSweep(ctx, units[i].ID, Full); err != nil {
			return nil, err
		}
		if units[i].LastQuick, err = s.lastSweep(ctx, units[i].ID, Quick); err != nil {
			return nil, err
		}
	}
	return units, nil
}

func (s *Store) lastSweep(ctx context.Context, unitID int64, kind SweepKind) (*SweepInfo, error) {
	var si SweepInfo
	err := s.pool.QueryRow(ctx, `
		SELECT id, status, started_at, finished_at, pages, expected, seen, new_count, price_changes, removed, error
		FROM sweeps WHERE unit_id = $1 AND kind = $2 ORDER BY started_at DESC LIMIT 1`, unitID, kind).
		Scan(&si.ID, &si.Status, &si.StartedAt, &si.FinishedAt, &si.Pages, &si.Expected, &si.Seen,
			&si.New, &si.Changes, &si.Removed, &si.Error)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &si, err
}
