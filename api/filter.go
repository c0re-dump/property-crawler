package api

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/c0re-dump/property-crawler/store"
)

// ParseFilter reads a search from URL parameters. The JSON API and the web page
// both use it, so the same parameters always find the same ads. All optional:
//
//	unit=1,2  status=active|removed|all
//	min_price, max_price, min_ppm2, max_ppm2, min_area, max_area,
//	min_floor, max_floor, not_top_floor=true, min_year, max_year
//	construction=built|under_construction  heating=tec|local
//	build_type=Тухла,Панел (any of)  features=Асансьор,С паркинг (all of)
//	private=true|false  tier=TOP,VIP,regular  since=2026-12-01 (first seen by us)
//	posted=7d (posted on imot.bg in the last 7 days)
//	sort=price|-price|ppm2|-ppm2|area|-area|floor|-floor|year|-year|first_seen|-first_seen|change|-change|posted|-posted|published|-published
//	street=бул. Витоша,ул. Алабин (any of)  q=words that must all be in the street or description
//	price_move=down|up (direction of the last price change)  price_changed=7d (it was in the last 7 days)
//	favourites=true (including taken-down ones, unless status is given)
//	lists can also be repeated: build_type=Тухла&build_type=Панел
//	limit (default 50, max 500), offset
func ParseFilter(v url.Values) (store.ListingFilter, error) {
	q := params{v, nil}
	f := store.ListingFilter{
		UnitIDs:           q.int64s("unit"),
		Status:            q.str("status"),
		MinPrice:          q.int("min_price"),
		MaxPrice:          q.int("max_price"),
		MinPPM2:           q.float("min_ppm2"),
		MaxPPM2:           q.float("max_ppm2"),
		MinArea:           q.float("min_area"),
		MaxArea:           q.float("max_area"),
		MinFloor:          q.int("min_floor"),
		MaxFloor:          q.int("max_floor"),
		Favourites:        q.str("favourites") == "true",
		NotTopFloor:       q.str("not_top_floor") == "true",
		MinYear:           q.int("min_year"),
		MaxYear:           q.int("max_year"),
		Construction:      q.str("construction"),
		Heating:           q.str("heating"),
		BuildTypes:        q.list("build_type"),
		Features:          q.list("features"),
		Private:           q.bool("private"),
		Streets:           q.list("street"),
		PriceChangedSince: q.daysAgo("price_changed"),
		PriceMove:         q.str("price_move"),
		Text:              q.str("q"),
		Tiers:             q.list("tier"),
		SeenSince:         q.time("since"),
		PostedSince:       q.daysAgo("posted"),
		Sort:              q.str("sort"),
	}
	if v := q.int("limit"); v != nil {
		f.Limit = *v
	}
	if v := q.int("offset"); v != nil {
		f.Offset = *v
	}
	if q.err != nil {
		return f, q.err
	}
	if _, ok := store.SortOptions[f.Sort]; f.Sort != "" && !ok {
		return f, fmt.Errorf("unknown sort %q", f.Sort)
	}
	if f.Favourites && f.Status == "" {
		f.Status = "all" // a favourite shouldn't vanish from the list when it's taken down
	}
	switch f.PriceMove {
	case "", "down", "up":
	default:
		return f, fmt.Errorf("unknown price_move %q", f.PriceMove)
	}
	switch f.Status {
	case "", "active", "removed", "all":
	default:
		return f, fmt.Errorf("unknown status %q", f.Status)
	}
	return f, nil
}

// params reads query parameters and remembers the first bad one.
type params struct {
	v   url.Values
	err error
}

func (p *params) str(k string) string { return strings.TrimSpace(p.v.Get(k)) }

func (p *params) list(k string) []string {
	var out []string
	for _, s := range strings.Split(strings.Join(p.v[k], ","), ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (p *params) int(k string) *int {
	s := p.str(k)
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		p.bad(k, s)
		return nil
	}
	return &n
}

func (p *params) int64s(k string) []int64 {
	var out []int64
	for _, s := range p.list(k) {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			p.bad(k, s)
			return nil
		}
		out = append(out, n)
	}
	return out
}

func (p *params) float(k string) *float64 {
	s := p.str(k)
	if s == "" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		p.bad(k, s)
		return nil
	}
	return &f
}

func (p *params) bool(k string) *bool {
	switch p.str(k) {
	case "":
		return nil
	case "true":
		t := true
		return &t
	case "false":
		f := false
		return &f
	}
	p.bad(k, p.str(k))
	return nil
}

func (p *params) time(k string) *time.Time {
	s := p.str(k)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	p.bad(k, s)
	return nil
}

// daysAgo reads "7d" as the moment 7 days ago.
func (p *params) daysAgo(k string) *time.Time {
	s := p.str(k)
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
	if err != nil || !strings.HasSuffix(s, "d") || n < 1 || n > 36500 {
		p.bad(k, s)
		return nil
	}
	t := time.Now().AddDate(0, 0, -n)
	return &t
}

func (p *params) bad(k, v string) {
	if p.err == nil {
		p.err = fmt.Errorf("bad value for %s: %q", k, v)
	}
}
