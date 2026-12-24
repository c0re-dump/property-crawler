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

// listings searches ads; see ParseFilter for the parameters.
func (a *API) listings(w http.ResponseWriter, r *http.Request) {
	f, err := ParseFilter(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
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
