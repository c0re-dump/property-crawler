package store

import (
	"testing"
	"time"

	"github.com/c0re-dump/property-crawler/imot"
)

func TestHistoryPoints(t *testing.T) {
	p := func(n int) *int { return &n }
	posted := time.Date(2026, 12, 1, 10, 0, 30, 0, time.UTC)
	moved := time.Date(2026, 12, 5, 9, 45, 0, 0, time.UTC)
	seen := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)

	// two changes in the same minute stay two, in order; the start is when it was posted
	got := historyPoints([]imot.PastPrice{{PriceEUR: p(300)}, {At: moved, PriceEUR: p(290)}, {At: moved, PriceEUR: p(280)}}, &posted, p(280), seen)
	if len(got) != 3 || !got[0].At.Equal(posted) || !got[1].At.Equal(moved) || !got[2].At.After(moved) {
		t.Errorf("points = %+v", got)
	}
	// imot.bg's list is behind what we saw: keep our price at the end
	got = historyPoints([]imot.PastPrice{{PriceEUR: p(300)}}, &posted, p(280), seen)
	if len(got) != 2 || *got[1].PriceEUR != 280 || !got[1].At.Equal(seen) {
		t.Errorf("points = %+v", got)
	}
	// posting time unknown or impossible
	for _, when := range []*time.Time{nil, &seen} {
		got = historyPoints([]imot.PastPrice{{PriceEUR: p(300)}, {At: moved, PriceEUR: p(280)}}, when, p(280), seen)
		if len(got) != 2 || !got[0].At.Before(moved) {
			t.Errorf("points = %+v", got)
		}
	}
}
