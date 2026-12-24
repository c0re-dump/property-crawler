package web

import (
	"net/url"
	"testing"
	"time"

	"github.com/c0re-dump/property-crawler/store"
)

func TestColumnsToggleAndKeepFilters(t *testing.T) {
	q := url.Values{"max_price": {"300000"}, "features": {"A", "B"}, "min_area": {""}, "page": {"3"}, "sort": {"price"}}
	cols := columns(q, "price")
	if got, want := cols[0].URL, "/?features=A&features=B&max_price=300000&sort=-price"; got != want || cols[0].Arrow != "▲" {
		t.Errorf("sorted column: %q %q, want %q ▲", got, cols[0].Arrow, want)
	}
	if got, want := cols[3].URL, "/?features=A&features=B&max_price=300000&sort=-area"; got != want {
		t.Errorf("other column: %q, want %q", got, want)
	}
}

func TestPages(t *testing.T) {
	var got []int
	for _, p := range pages(url.Values{}, 9, 18) {
		got = append(got, p.N)
	}
	want := []int{1, 0, 7, 8, 9, 10, 11, 0, 18}
	if len(got) != len(want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pages = %v, want %v", got, want)
		}
	}
	if pages(url.Values{}, 1, 1) != nil {
		t.Error("a single page needs no links")
	}
}

func TestFormatting(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1\u00a0000", 1234567: "1\u00a0234\u00a0567"} {
		if got := money(n); got != want {
			t.Errorf("money(%d) = %q, want %q", n, got, want)
		}
	}
	day := 24 * time.Hour
	for d, want := range map[time.Duration]string{
		5 * time.Minute: "just now", 90 * time.Minute: "1 hour ago", 3 * day: "3 days ago",
		20 * day: "2 weeks ago", 90 * day: "3 months ago", 800 * day: "2 years ago",
	} {
		if got := ago(d); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestPriceChange(t *testing.T) {
	p := func(n int) *int { return &n }
	up, down := "UP", "DOWN"
	day := func(d int) time.Time { return time.Date(2026, 12, d, 9, 0, 0, 0, time.UTC) }

	// 420 → 399 → 420: the last change is up, overall nothing
	changed := day(18)
	c := priceChange(store.Listing{PriceChangedAt: &changed, PriceEUR: p(420000), PrevPrice: p(399000), FirstPrice: p(420000), PriceMove: &up},
		[]store.PricePoint{{At: day(1), PriceEUR: p(420000)}, {At: day(15), PriceEUR: p(399000)}, {At: day(18), PriceEUR: p(420000)}}, time.UTC)
	if c.Down || c.Amount != "21\u00a0000" || c.Percent != "+5%" || c.At == nil || !c.At.Equal(day(18)) || c.Overall != "0 overall" {
		t.Errorf("up: %+v", c)
	}
	c = priceChange(store.Listing{PriceEUR: p(378000), PrevPrice: p(380000), FirstPrice: p(380000), PriceMove: &down},
		[]store.PricePoint{{At: day(1), PriceEUR: p(380000)}, {At: day(17), PriceEUR: p(378000)}}, time.UTC)
	if !c.Down || c.Percent != "−0.5%" || c.Overall != "" {
		t.Errorf("down: %+v", c)
	}
	// only imot.bg's marker so far
	if c = priceChange(store.Listing{PriceEUR: p(1), PriceMove: &down}, nil, time.UTC); !c.Down || c.Amount != "" {
		t.Errorf("marker only: %+v", c)
	}
	if priceChange(store.Listing{PriceEUR: p(1)}, nil, time.UTC) != nil {
		t.Error("no move expected")
	}
}
