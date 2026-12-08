package crawler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/store"
)

var unit = store.Unit{ID: 1, UnitKey: store.UnitKey{Deal: "prodazhbi", Region: "grad-sofiya", Neighbourhood: "tsentar", Type: "tristaen"}}

func card(i int, price int) imot.Card {
	id := fmt.Sprintf("1c%015d", i)
	return imot.Card{ID: id, URL: "https://www.imot.bg/obiava-" + id + "-prodava-tristaen-apartament-grad-sofiya-tsentar", PriceEUR: &price}
}

// fakeSite serves ads 40 per page, filtered by price like imot.bg, with a result cap.
type fakeSite struct {
	ads      []imot.Card
	cap      int
	failPage int // return an error for this page (0 = never)
	queries  []imot.Query
}

func (f *fakeSite) Search(_ context.Context, q imot.Query) (*imot.SearchPage, error) {
	f.queries = append(f.queries, q)
	if f.failPage != 0 && q.Page == f.failPage {
		return nil, errors.New("boom")
	}
	var match []imot.Card
	for _, a := range f.ads {
		if q.PriceMin > 0 || q.PriceMax > 0 {
			if a.PriceEUR == nil || *a.PriceEUR < q.PriceMin || (q.PriceMax > 0 && *a.PriceEUR > q.PriceMax) {
				continue
			}
		}
		match = append(match, a)
	}
	total := len(match)
	if f.cap > 0 && total > f.cap {
		total, match = f.cap, match[:f.cap]
	}
	page := max(q.Page, 1)
	from := min((page-1)*imot.PageSize, len(match))
	to := min(from+imot.PageSize, len(match))
	return &imot.SearchPage{Total: total, Cards: match[from:to]}, nil
}

func newCrawler(s Searcher) *Crawler {
	return New(s, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestFullSweepReadsAllPages(t *testing.T) {
	site := &fakeSite{}
	for i := 0; i < 883; i++ {
		site.ads = append(site.ads, card(i, 100_000+i))
	}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cards) != 883 || !res.Complete || res.Expected != 883 || res.Pages != 23 || res.PricedOnly {
		t.Errorf("got %d cards, complete=%v expected=%d pages=%d pricedOnly=%v", len(res.Cards), res.Complete, res.Expected, res.Pages, res.PricedOnly)
	}
	if site.queries[0].Sort != 0 {
		t.Errorf("full sweep used sort=%d, want site default", site.queries[0].Sort)
	}
}

func TestQuickSweepUsesLast3Days(t *testing.T) {
	site := &fakeSite{ads: []imot.Card{card(1, 1), card(2, 2)}}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Quick)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cards) != 2 || site.queries[0].Sort != 5 || len(site.queries) != 1 {
		t.Errorf("cards=%d queries=%+v", len(res.Cards), site.queries)
	}
}

func TestExactlyFullLastPage(t *testing.T) {
	site := &fakeSite{}
	for i := 0; i < 80; i++ { // two full pages; page 3 comes back empty
		site.ads = append(site.ads, card(i, i+1))
	}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err != nil || len(res.Cards) != 80 || !res.Complete || res.Pages != 3 {
		t.Errorf("err=%v cards=%d complete=%v pages=%d", err, len(res.Cards), res.Complete, res.Pages)
	}
}

func TestErrorMidSweepIsReported(t *testing.T) {
	site := &fakeSite{failPage: 3}
	for i := 0; i < 200; i++ {
		site.ads = append(site.ads, card(i, i+1))
	}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err == nil || res.Complete {
		t.Errorf("want error and incomplete, got err=%v complete=%v", err, res.Complete)
	}
}

func TestForeignAdsAreDropped(t *testing.T) {
	other := card(99, 5)
	other.URL = "https://www.imot.bg/obiava-" + other.ID + "-prodava-tristaen-apartament-grad-sofiya-lozenets"
	street := card(98, 6)
	street.URL += "-ul-budapeshta"
	site := &fakeSite{ads: []imot.Card{card(1, 1), other, street}}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cards) != 2 || res.Foreign != 1 {
		t.Errorf("cards=%d foreign=%d", len(res.Cards), res.Foreign)
	}
}

func TestOverCapIsSplitByPrice(t *testing.T) {
	site := &fakeSite{cap: 1001}
	for i := 0; i < 2500; i++ {
		site.ads = append(site.ads, card(i, 50_000+i*400))
	}
	noPrice := card(5000, 0)
	noPrice.PriceEUR = nil
	site.ads = append(site.ads, noPrice)

	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cards) != 2500 || !res.Complete || !res.PricedOnly {
		t.Errorf("cards=%d complete=%v pricedOnly=%v pages=%d", len(res.Cards), res.Complete, res.PricedOnly, res.Pages)
	}
}

func TestFarFewerThanReportedIsIncomplete(t *testing.T) {
	site := &shortSite{fakeSite{ads: []imot.Card{card(1, 1), card(2, 2)}}}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err != nil || res.Complete {
		t.Errorf("err=%v complete=%v, want incomplete", err, res.Complete)
	}
}

// shortSite claims 100 results but only shows the ads it has.
type shortSite struct{ fakeSite }

func (s *shortSite) Search(ctx context.Context, q imot.Query) (*imot.SearchPage, error) {
	p, err := s.fakeSite.Search(ctx, q)
	if p != nil {
		p.Total = 100
	}
	return p, err
}

func TestUnknownCountIsIncomplete(t *testing.T) {
	site := &noCountSite{}
	res, err := newCrawler(site).Sweep(context.Background(), unit, store.Full)
	if err != nil || res.Complete {
		t.Errorf("err=%v complete=%v, want incomplete", err, res.Complete)
	}
}

// noCountSite returns a page with no result count and no ads (e.g. an unexpected page).
type noCountSite struct{}

func (noCountSite) Search(context.Context, imot.Query) (*imot.SearchPage, error) {
	return &imot.SearchPage{Total: -1}, nil
}
