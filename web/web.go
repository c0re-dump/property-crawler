// Package web serves the page for browsing ads: one table with filters beside
// it, rendered on the server. The whole search lives in the page address, using
// the same parameters as the JSON API's /listings, plus page=N.
package web

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/c0re-dump/property-crawler/api"
	"github.com/c0re-dump/property-crawler/store"
)

//go:embed page.html static
var files embed.FS

const (
	perPage     = 50
	maxPage     = 10000
	defaultSort = "-posted"
)

type Web struct {
	store *store.Store
	loc   *time.Location // for showing dates
	log   *slog.Logger
	page  *template.Template
}

func New(s *store.Store, loc *time.Location, log *slog.Logger) *Web {
	w := &Web{store: s, loc: loc, log: log}
	w.page = template.Must(template.New("page.html").Funcs(template.FuncMap{
		"money": money,
		"area":  func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) },
		"round": func(f float64) string { return money(int(math.Round(f))) },
		"ago":   func(t time.Time) string { return ago(time.Since(t)) },
		// optional fields are pointers, which templates can't compare by value
		"is":      func(p *string, s string) bool { return p != nil && *p == s },
		"changed": func(now, before *int) bool { return now != nil && before != nil && *now != *before },
		"date":    func(t time.Time) string { return t.In(loc).Format("2 Jan 2006, 15:04") },
	}).ParseFS(files, "page.html"))
	return w
}

func (w *Web) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", w.browse)
	mux.Handle("GET /static/", http.FileServerFS(files))
	// refuse form posts that another website makes your browser send
	mux.Handle("POST /favourites/{id}", http.NewCrossOriginProtection().Handler(http.HandlerFunc(w.favourite)))
}

// view is everything page.html shows.
type view struct {
	Error string // a bad parameter in the address

	// the form
	Q             url.Values
	Units         []option // only when there is more than one
	Posted        []option
	Streets       []option
	Moved         []option
	Changed       []option
	Seller        []option
	Construction  []option
	Heating       []option
	Status        []option
	BuildTypes    []option
	Features      []option
	Favourites    bool
	NotTopFloor   bool
	Sort          string
	HiddenUnknown int // ads left out only because their details aren't known yet

	// the results
	Columns  []column
	Listings []row
	Total    int
	From, To int
	Pages    []pageLink
	First    string // address of page 1
}

type row struct {
	store.Listing
	Change *change // nil = the price hasn't moved
}

type option struct {
	Value, Label string
	On           bool
}

type column struct {
	Label, URL, Class string
	Arrow             string // ▲/▼ on the sorted column
	AriaSort          string
}

type pageLink struct {
	N    int // 0 = a gap
	URL  string
	Here bool
}

func (w *Web) browse(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v, err := w.build(r.Context(), q)
	if err != nil {
		w.log.Error("web page error", "err", err)
		http.Error(rw, "Something went wrong, see the crawler's log.", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer // so a template error doesn't leave half a page
	if err := w.page.Execute(&buf, v); err != nil {
		w.log.Error("web page error", "err", err)
		http.Error(rw, "Something went wrong, see the crawler's log.", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	if v.Error != "" {
		rw.WriteHeader(http.StatusBadRequest)
	}
	buf.WriteTo(rw)
}

// favourite handles the star: on=true marks the ad, anything else unmarks it.
// page.js sends it in the background; without JavaScript it reloads the search.
func (w *Web) favourite(rw http.ResponseWriter, r *http.Request) {
	found, err := w.store.SetFavourite(r.Context(), r.PathValue("id"), r.PostFormValue("on") == "true")
	switch {
	case err != nil:
		w.log.Error("web page error", "err", err)
		http.Error(rw, "Something went wrong, see the crawler's log.", http.StatusInternalServerError)
	case !found:
		http.Error(rw, "There is no such ad.", http.StatusNotFound)
	default:
		back := "/"
		if ref, err := url.Parse(r.Referer()); err == nil && ref.RawQuery != "" {
			back += "?" + ref.RawQuery
		}
		http.Redirect(rw, r, back, http.StatusSeeOther)
	}
}

func (w *Web) build(ctx context.Context, q url.Values) (*view, error) {
	f, badParam := api.ParseFilter(q)

	opts, err := w.store.FilterOptions(ctx)
	if err != nil {
		return nil, err
	}
	units, err := w.store.Units(ctx)
	if err != nil {
		return nil, err
	}

	v := &view{Q: q, Sort: f.Sort, NotTopFloor: f.NotTopFloor}
	if v.Sort == "" {
		v.Sort = defaultSort
	}
	if len(units) > 1 {
		v.Units = append(v.Units, option{"", "All", len(f.UnitIDs) == 0})
		for _, u := range units {
			label := u.Neighbourhood + " · " + u.Type
			if u.Deal == "naemi" {
				label += " · rent"
			}
			v.Units = append(v.Units, option{strconv.FormatInt(u.ID, 10), label, slices.Contains(f.UnitIDs, u.ID)})
		}
	}
	v.Posted = choices(q.Get("posted"), "", "Any time", "1d", "Last 24 hours", "3d", "Last 3 days", "7d", "Last 7 days", "30d", "Last 30 days")
	streets := []string{"", "Any"}
	for _, s := range opts.Streets {
		streets = append(streets, s.Street, fmt.Sprintf("%s (%d)", s.Street, s.Ads))
	}
	v.Streets = choices(q.Get("street"), streets...)
	v.Changed = choices(q.Get("price_changed"), "", "Any time", "1d", "Last 24 hours", "3d", "Last 3 days", "7d", "Last 7 days", "30d", "Last 30 days")
	v.Moved = choices(q.Get("price_move"), "", "Any", "down", "Down ▼", "up", "Up ▲")
	v.Seller = choices(q.Get("private"), "", "Any", "true", "Private", "false", "Agency")
	v.Construction = choices(q.Get("construction"), "", "Any", "built", "Built", "under_construction", "Under construction")
	v.Heating = choices(q.Get("heating"), "", "Any", "tec", "ТЕЦ (district)", "local", "Local")
	v.Status = choices(q.Get("status"), "", "Listed now", "removed", "Taken down", "all", "Both")
	if v.Favourites = f.Favourites; v.Favourites {
		v.Status = choices(q.Get("status"), "", "Both", "active", "Listed now", "removed", "Taken down")
	}
	v.BuildTypes = checks(opts.BuildTypes, f.BuildTypes)
	v.Features = checks(opts.Features, f.Features)

	if badParam != nil {
		v.Error = badParam.Error()
		return v, nil
	}
	if len(f.BuildTypes) > 0 || len(f.Features) > 0 || f.Private != nil || f.Text != "" {
		v.HiddenUnknown = opts.NoDetails
	}

	page, _ := strconv.Atoi(q.Get("page"))
	page = min(max(page, 1), maxPage)
	f.Sort, f.Limit, f.Offset = v.Sort, perPage, (page-1)*perPage
	ads, total, err := w.store.SearchListings(ctx, f)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(ads))
	for i, l := range ads {
		ids[i] = l.ID
	}
	past, err := w.store.PriceHistories(ctx, ids)
	if err != nil {
		return nil, err
	}
	v.Total = total
	for _, l := range ads {
		v.Listings = append(v.Listings, row{l, priceChange(l, past[l.ID], w.loc)})
	}

	if n := len(v.Listings); n > 0 {
		v.From, v.To = f.Offset+1, f.Offset+n
	}
	v.Columns = columns(q, v.Sort)
	v.First = address(q, "page", "")
	v.Pages = pages(q, page, (v.Total+perPage-1)/perPage)
	return v, nil
}

// choices builds a drop-down from value, label pairs. A value from the address
// that isn't among them (e.g. posted=14d) is added, so the form shows what is applied.
func choices(current string, pairs ...string) []option {
	var out []option
	found := false
	for i := 0; i < len(pairs); i += 2 {
		on := pairs[i] == current
		found = found || on
		out = append(out, option{pairs[i], pairs[i+1], on})
	}
	if !found {
		out = append(out, option{current, current, true})
	}
	return out
}

// checks builds checkboxes; ticked values stay visible even if no ad has them now.
func checks(known, ticked []string) []option {
	var out []option
	for _, k := range known {
		out = append(out, option{k, k, slices.Contains(ticked, k)})
	}
	for _, t := range ticked {
		if !slices.Contains(known, t) {
			out = append(out, option{t, t, true})
		}
	}
	return out
}

// columns builds the table headers. Clicking the sorted column reverses it;
// clicking another one starts from its more useful end.
func columns(q url.Values, sort string) []column {
	cols := []struct{ label, class, key, first string }{
		{"Price", "num", "price", "price"},
		{"Change", "num", "change", "change"},
		{"€/m²", "num", "ppm2", "ppm2"},
		{"m²", "num", "area", "-area"},
		{"Floor", "num", "floor", "floor"},
		{"Year", "num", "year", "-year"},
		{"Posted", "", "posted", "-posted"},
	}
	var out []column
	for _, c := range cols {
		col, next := column{Label: c.label, Class: c.class}, c.first
		switch sort {
		case c.key:
			col.Arrow, col.AriaSort, next = "▲", "ascending", "-"+c.key
		case "-" + c.key:
			col.Arrow, col.AriaSort, next = "▼", "descending", c.key
		}
		if next == defaultSort {
			next = ""
		}
		col.URL = address(q, "sort", next)
		out = append(out, col)
	}
	return out
}

// pages links the first, last and nearby pages, with gaps between.
func pages(q url.Values, here, last int) []pageLink {
	if last < 2 {
		return nil
	}
	var out []pageLink
	prev := 0
	for n := 1; n <= last; n++ {
		if n != 1 && n != last && (n < here-2 || n > here+2) {
			continue
		}
		if n > prev+1 {
			out = append(out, pageLink{})
		}
		val := strconv.Itoa(n)
		if n == 1 {
			val = ""
		}
		out = append(out, pageLink{N: n, URL: address(q, "page", val), Here: n == here})
		prev = n
	}
	return out
}

// address is the current search with one parameter changed ("" removes it).
// Anything but a page change goes back to page 1.
func address(q url.Values, key, value string) string {
	c := url.Values{}
	for k, vs := range q {
		for _, val := range vs {
			if val != "" && k != key && k != "page" {
				c.Add(k, val)
			}
		}
	}
	if value != "" {
		c.Set(key, value)
	}
	return "/?" + c.Encode()
}

// money writes 1234567 as "1 234 567" (with non-breaking spaces).
func money(n int) string {
	s := strconv.Itoa(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString("\u00a0")
		}
		b.WriteRune(r)
	}
	return b.String()
}

func ago(d time.Duration) string {
	days := int(d.Hours() / 24)
	switch {
	case d < time.Hour:
		return "just now"
	case days < 1:
		return plural(int(d.Hours()), "hour")
	case days < 14:
		return plural(days, "day")
	case days < 60:
		return plural(days/7, "week")
	case days < 730:
		return plural(days/30, "month")
	}
	return plural(days/365, "year")
}

func plural(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s ago", n, unit)
}
