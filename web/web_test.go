package web

import (
	"net/url"
	"testing"
	"time"
)

func TestColumnsToggleAndKeepFilters(t *testing.T) {
	q := url.Values{"max_price": {"300000"}, "features": {"A", "B"}, "min_area": {""}, "page": {"3"}, "sort": {"price"}}
	cols := columns(q, "price")
	if got, want := cols[0].URL, "/?features=A&features=B&max_price=300000&sort=-price"; got != want || cols[0].Arrow != "▲" {
		t.Errorf("sorted column: %q %q, want %q ▲", got, cols[0].Arrow, want)
	}
	if got, want := cols[2].URL, "/?features=A&features=B&max_price=300000&sort=-area"; got != want {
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
