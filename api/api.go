// Package api serves the stored data over HTTP as JSON. It only reads from the
// database and never talks to imot.bg.
//
//	GET /units                    units with ad counts and their latest sweeps
//	GET /listings?…               search ads (filters and sort below)
//	GET /listings/{id}            one ad with description, photos, price history, events
//	GET /events?…                 change log, newest first
//	GET /healthz
package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/c0re-dump/property-crawler/store"
)

type API struct {
	store *store.Store
	log   *slog.Logger
}

func New(s *store.Store, log *slog.Logger) *API {
	return &API{store: s, log: log}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /units", a.units)
	mux.HandleFunc("GET /listings", a.listings)
	mux.HandleFunc("GET /listings/{id}", a.listing)
	mux.HandleFunc("GET /events", a.events)
	return mux
}

func (a *API) units(w http.ResponseWriter, r *http.Request) {
	units, err := a.store.Units(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, units)
}

// listings filters (all optional):
//
//	unit=1,2  status=active|removed|all
//	min_price, max_price, min_ppm2, max_ppm2, min_area, max_area,
//	min_floor, max_floor, not_top_floor=true, min_year, max_year
//	construction=built|under_construction  heating=tec|local
//	build_type=Тухла,Панел (any of)  features=Асансьор,С паркинг (all of)
//	private=true|false  tier=TOP,VIP,regular  since=2026-12-01 (first seen)
//	sort=price|-price|ppm2|-ppm2|area|-area|floor|-floor|year|-year|first_seen|-first_seen|published|-published
//	limit (default 50, max 500), offset
func (a *API) listings(w http.ResponseWriter, r *http.Request) {
	q := params{r.URL.Query(), nil}
	f := store.ListingFilter{
		UnitIDs:      q.int64s("unit"),
		Status:       q.str("status"),
		MinPrice:     q.int("min_price"),
		MaxPrice:     q.int("max_price"),
		MinPPM2:      q.float("min_ppm2"),
		MaxPPM2:      q.float("max_ppm2"),
		MinArea:      q.float("min_area"),
		MaxArea:      q.float("max_area"),
		MinFloor:     q.int("min_floor"),
		MaxFloor:     q.int("max_floor"),
		NotTopFloor:  q.str("not_top_floor") == "true",
		MinYear:      q.int("min_year"),
		MaxYear:      q.int("max_year"),
		Construction: q.str("construction"),
		Heating:      q.str("heating"),
		BuildTypes:   q.list("build_type"),
		Features:     q.list("features"),
		Private:      q.bool("private"),
		Tiers:        q.list("tier"),
		SeenSince:    q.time("since"),
		Sort:         q.str("sort"),
	}
	if v := q.int("limit"); v != nil {
		f.Limit = *v
	}
	if v := q.int("offset"); v != nil {
		f.Offset = *v
	}
	if q.err != nil {
		writeError(w, http.StatusBadRequest, q.err)
		return
	}
	if _, ok := store.SortOptions[f.Sort]; f.Sort != "" && !ok {
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown sort %q", f.Sort))
		return
	}
	switch f.Status {
	case "", "active", "removed", "all":
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown status %q", f.Status))
		return
	}

	list, total, err := a.store.SearchListings(r.Context(), f)
	if err != nil {
		a.fail(w, err)
		return
	}
	if list == nil {
		list = []store.Listing{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "listings": list})
}

func (a *API) listing(w http.ResponseWriter, r *http.Request) {
	l, err := a.store.GetListing(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	if l == nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("no listing %q", r.PathValue("id")))
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// events filters: unit=1  kind=new,price_change,removed,reappeared  since=2026-12-01  limit
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	q := params{r.URL.Query(), nil}
	f := store.EventFilter{Kinds: q.list("kind"), Since: q.time("since")}
	if ids := q.int64s("unit"); len(ids) > 0 {
		f.UnitID = &ids[0]
	}
	if v := q.int("limit"); v != nil {
		f.Limit = *v
	}
	if q.err != nil {
		writeError(w, http.StatusBadRequest, q.err)
		return
	}
	ev, err := a.store.Events(r.Context(), f)
	if err != nil {
		a.fail(w, err)
		return
	}
	if ev == nil {
		ev = []store.Event{}
	}
	writeJSON(w, http.StatusOK, ev)
}

func (a *API) fail(w http.ResponseWriter, err error) {
	a.log.Error("api error", "err", err)
	writeError(w, http.StatusInternalServerError, fmt.Errorf("internal error"))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// params reads query parameters and remembers the first bad one.
type params struct {
	v   url.Values
	err error
}

func (p *params) str(k string) string { return strings.TrimSpace(p.v.Get(k)) }

func (p *params) list(k string) []string {
	var out []string
	for _, s := range strings.Split(p.str(k), ",") {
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

func (p *params) bad(k, v string) {
	if p.err == nil {
		p.err = fmt.Errorf("bad value for %s: %q", k, v)
	}
}
