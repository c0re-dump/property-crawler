package tracker

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c0re-dump/property-crawler/crawler"
	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/store"
)

func ip(n int) *int { return &n }

func card(id string, price *int) imot.Card {
	return imot.Card{
		ID: id, URL: "https://www.imot.bg/obiava-" + id + "-prodava-tristaen-apartament-grad-sofiya-tsentar",
		Title: "Продава 3-СТАЕН", Location: "град София, Център", PriceEUR: price,
		PriceText: fmt.Sprint(price), Tier: imot.TierRegular,
	}
}

func TestDiff(t *testing.T) {
	existing := map[string]store.ListingState{
		"same":     {PriceEUR: ip(100)},
		"cheaper":  {PriceEUR: ip(200)},
		"onreq":    {PriceEUR: nil},
		"priced":   {PriceEUR: ip(300)},
		"back":     {PriceEUR: ip(400), Status: "removed"},
		"unpriced": {PriceEUR: nil},
	}
	ch := Diff(existing, []imot.Card{
		card("same", ip(100)),
		card("cheaper", ip(190)),
		card("onreq", ip(250)), // price appeared
		card("priced", nil),    // price became "on request"
		card("back", ip(400)),  // came back after being removed
		card("unpriced", nil),  // still no price: no change
		card("fresh", ip(500)), // never seen
	})
	if len(ch.New) != 1 || ch.New[0].ID != "fresh" {
		t.Errorf("new = %v", ch.New)
	}
	if len(ch.Seen) != 6 {
		t.Errorf("seen = %d, want 6", len(ch.Seen))
	}
	changed := map[string]bool{}
	for _, pc := range ch.PriceChanges {
		changed[pc.ID] = true
	}
	if len(changed) != 3 || !changed["cheaper"] || !changed["onreq"] || !changed["priced"] {
		t.Errorf("price changes = %+v", ch.PriceChanges)
	}
	if len(ch.Reappeared) != 1 || ch.Reappeared[0] != "back" {
		t.Errorf("reappeared = %v", ch.Reappeared)
	}
}

// TestLifecycle runs a sequence of sweeps against a real database:
// new → price change → missed once → missed twice (removed) → back again.
// It needs TEST_DATABASE_URL pointing at an empty, disposable database.
func TestLifecycle(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	resetDB(t, url)
	st, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	units, err := st.SyncUnits(ctx, []store.UnitKey{{Deal: "prodazhbi", Region: "grad-sofiya", Neighbourhood: "tsentar", Type: "tristaen"}})
	if err != nil {
		t.Fatal(err)
	}
	u := units[0]

	tr := New(st)
	clock := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	tr.now = func() time.Time { clock = clock.Add(time.Hour); return clock }

	sweep := func(kind store.SweepKind, complete bool, cards ...imot.Card) store.Applied {
		t.Helper()
		id, err := st.StartSweep(ctx, u.ID, kind)
		if err != nil {
			t.Fatal(err)
		}
		a, err := tr.Apply(ctx, u, id, kind, crawler.Result{Cards: cards, Complete: complete})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	status := func(id string) string {
		l, err := st.GetListing(ctx, id)
		if err != nil || l == nil {
			t.Fatalf("GetListing(%s): %v %v", id, l, err)
		}
		return l.Status
	}

	a := sweep(store.Full, true, card("A", ip(100_000)), card("B", ip(200_000)))
	expect(t, "first sweep", a, store.Applied{New: 2})

	a = sweep(store.Quick, true, card("A", ip(95_000)))
	expect(t, "price drop", a, store.Applied{PriceChanges: 1})

	a = sweep(store.Full, true, card("A", ip(95_000)))
	expect(t, "B missed once", a, store.Applied{})
	if status("B") != "active" {
		t.Error("B removed after one miss")
	}

	a = sweep(store.Full, false, card("A", ip(95_000))) // incomplete: doesn't count
	expect(t, "incomplete sweep", a, store.Applied{})

	a = sweep(store.Full, true, card("A", ip(95_000)))
	expect(t, "B missed twice", a, store.Applied{Removed: 1})
	if status("B") != "removed" {
		t.Error("B not removed after two misses")
	}

	a = sweep(store.Quick, true, card("B", ip(180_000)))
	expect(t, "B back, cheaper", a, store.Applied{Reappeared: 1, PriceChanges: 1})
	if status("B") != "active" {
		t.Error("B not active again")
	}

	d, _ := st.GetListing(ctx, "A")
	if len(d.PriceHistory) != 2 || *d.PriceHistory[1].PriceEUR != 95_000 {
		t.Errorf("A price history = %+v", d.PriceHistory)
	}
	events, err := st.Events(ctx, store.EventFilter{ListingID: "B"})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for i := len(events) - 1; i >= 0; i-- {
		kinds = append(kinds, events[i].Kind)
	}
	if fmt.Sprint(kinds) != "[new removed reappeared price_change]" {
		t.Errorf("B events = %v", kinds)
	}

	list, total, err := st.SearchListings(ctx, store.ListingFilter{MaxPrice: ip(150_000), Sort: "price"})
	if err != nil || total != 1 || list[0].ID != "A" {
		t.Errorf("search: total=%d err=%v list=%+v", total, err, list)
	}
}

func expect(t *testing.T, what string, got, want store.Applied) {
	t.Helper()
	if got != want {
		t.Errorf("%s: applied %+v, want %+v", what, got, want)
	}
}

func resetDB(t *testing.T, url string) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(context.Background(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`)
	if err != nil {
		t.Fatal(err)
	}
}
