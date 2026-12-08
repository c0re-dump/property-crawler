// Package tracker compares what a sweep found with what the database knows and
// records the differences: new ads, price changes, ads that came back, and
// (after complete full sweeps) ads that were taken down.
package tracker

import (
	"context"
	"time"

	"github.com/c0re-dump/property-crawler/crawler"
	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/store"
)

// RemoveAfter is how many complete full sweeps in a row must miss an ad before
// it is marked removed. One miss can be an ad that shifted pages mid-sweep.
const RemoveAfter = 2

type Store interface {
	ListingStates(ctx context.Context, ids []string) (map[string]store.ListingState, error)
	ApplyChanges(ctx context.Context, c store.Changes) (store.Applied, error)
}

type Tracker struct {
	store Store
	now   func() time.Time
}

func New(s Store) *Tracker {
	return &Tracker{store: s, now: time.Now}
}

// Apply records one sweep's results for a unit.
func (t *Tracker) Apply(ctx context.Context, u store.Unit, sweepID int64, kind store.SweepKind, res crawler.Result) (store.Applied, error) {
	ids := make([]string, len(res.Cards))
	for i, c := range res.Cards {
		ids[i] = c.ID
	}
	existing, err := t.store.ListingStates(ctx, ids)
	if err != nil {
		return store.Applied{}, err
	}

	ch := Diff(existing, res.Cards)
	ch.UnitID = u.ID
	ch.SweepID = sweepID
	ch.At = t.now()
	ch.CheckRemovals = kind == store.Full && res.Complete
	ch.RemoveAfter = RemoveAfter
	ch.PricedOnly = res.PricedOnly
	return t.store.ApplyChanges(ctx, ch)
}

// Diff sorts a sweep's cards into new and already-known ads, and finds price
// changes and ads that are back after being marked removed. It is a pure
// function so the rules can be tested without a database.
func Diff(existing map[string]store.ListingState, cards []imot.Card) store.Changes {
	var ch store.Changes
	for _, c := range cards {
		old, known := existing[c.ID]
		if !known {
			ch.New = append(ch.New, c)
			continue
		}
		ch.Seen = append(ch.Seen, c)
		if !samePrice(old.PriceEUR, c.PriceEUR) {
			ch.PriceChanges = append(ch.PriceChanges, store.PriceChange{ID: c.ID, Old: old.PriceEUR, New: c.PriceEUR})
		}
		if old.Status == "removed" {
			ch.Reappeared = append(ch.Reappeared, c.ID)
		}
	}
	return ch
}

func samePrice(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
