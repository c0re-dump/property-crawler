// Package crawler runs one sweep of one unit: it pages through the unit's
// search results on imot.bg and returns every ad card it found. It does not
// touch the database; deciding what changed is the tracker's job.
package crawler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/store"
)

// Searcher is the part of imot.Client the crawler uses (an interface so tests can fake it).
type Searcher interface {
	Search(ctx context.Context, q imot.Query) (*imot.SearchPage, error)
}

const (
	sortNewest3Days = 5  // imot.bg sort=5: newest first, only ads from the last 3 days
	maxPagesHard    = 30 // never read more pages than this for one query (cap is ~26)
	splitMaxPrice   = 50_000_000
)

type Crawler struct {
	imot Searcher
	log  *slog.Logger
}

func New(s Searcher, log *slog.Logger) *Crawler {
	return &Crawler{imot: s, log: log}
}

type Result struct {
	Cards    []imot.Card // every ad of the unit found, each once
	Pages    int         // result pages requested
	Expected int         // result count the site reported for the unit (-1 = unknown)
	Foreign  int         // cards dropped because their URL names another area
	// Complete is true when every query was read to its last page. Only a
	// complete full sweep may be used to decide that ads were removed.
	Complete bool
	// PricedOnly is true when the unit was over the 1001-result cap and was read
	// in price ranges. Ads without a euro price can't be found that way, so they
	// must not be counted as missing.
	PricedOnly bool
}

// Sweep reads a unit's results. A quick sweep reads the "last 3 days" list;
// a full sweep reads everything.
func (c *Crawler) Sweep(ctx context.Context, u store.Unit, kind store.SweepKind) (Result, error) {
	q := imot.Query{Deal: u.Deal, Region: u.Region, Neighbourhood: u.Neighbourhood, Type: u.Type}
	if kind == store.Quick {
		q.Sort = sortNewest3Days
	}

	res := Result{Expected: -1}
	seen := map[string]bool{}

	first, err := c.search(ctx, u, q, 1, &res)
	if err != nil {
		return res, err
	}
	res.Expected = first.Total

	if kind == store.Full && first.Total >= imot.ResultCap {
		// The site never shows more than 1001 results, so read the unit in price ranges.
		c.log.Warn("unit is over the 1001-result cap, reading it in price ranges", "unit", u.UnitKey)
		res.PricedOnly = true
		res.Complete, err = c.readPriceRange(ctx, u, q, 1, splitMaxPrice, seen, &res)
	} else {
		res.Complete, err = c.readAllPages(ctx, u, q, first, seen, &res)
	}
	if err != nil {
		return res, err
	}

	// Reaching the last page isn't enough if we saw far fewer ads than the site
	// reported: that smells like a parsing problem, and trusting it could mark
	// many ads as removed. A few missing are normal (ads shift while we page).
	if res.Complete && res.Expected < 0 {
		c.log.Warn("the site didn't report a result count; treating the sweep as incomplete", "unit", u.UnitKey)
		res.Complete = false
	}
	if res.Complete && !res.PricedOnly && res.Expected > 0 && len(seen)*10 < res.Expected*9 {
		c.log.Warn("sweep saw far fewer ads than the site reported; treating it as incomplete",
			"unit", u.UnitKey, "seen", len(seen), "expected", res.Expected)
		res.Complete = false
	}

	if res.Foreign > 0 && len(res.Cards) == 0 {
		return res, fmt.Errorf("crawler: none of the %d ads found matched %s; the URL pattern check may be wrong", res.Foreign, u.UnitKey)
	}
	if res.Foreign > 0 {
		c.log.Info("dropped ads from other areas", "unit", u.UnitKey, "count", res.Foreign)
	}
	return res, nil
}

// readPriceRange reads ads priced in [lo, hi], halving the range while it is
// still over the cap. It returns whether every range was read to the end.
func (c *Crawler) readPriceRange(ctx context.Context, u store.Unit, q imot.Query, lo, hi int, seen map[string]bool, res *Result) (bool, error) {
	q.PriceMin, q.PriceMax = lo, hi
	first, err := c.search(ctx, u, q, 1, res)
	if err != nil {
		return false, err
	}
	if first.Total >= imot.ResultCap && hi-lo > 1000 {
		mid := lo + (hi-lo)/2
		okLow, err := c.readPriceRange(ctx, u, q, lo, mid, seen, res)
		if err != nil {
			return false, err
		}
		okHigh, err := c.readPriceRange(ctx, u, q, mid+1, hi, seen, res)
		return okLow && okHigh, err
	}
	complete, err := c.readAllPages(ctx, u, q, first, seen, res)
	return complete && first.Total < imot.ResultCap, err
}

// readAllPages pages through one query, starting from its already-fetched
// first page, until the results run out. It adds new cards to res and returns
// whether the end was reached.
func (c *Crawler) readAllPages(ctx context.Context, u store.Unit, q imot.Query, first *imot.SearchPage, seen map[string]bool, res *Result) (bool, error) {
	maxPages := maxPagesHard
	if first.Total >= 0 {
		maxPages = min(maxPagesHard, first.Total/imot.PageSize+3) // a little slack for ads shifting between pages
	}
	p := first
	for page := 1; ; page++ {
		if page > 1 {
			var err error
			if p, err = c.search(ctx, u, q, page, res); err != nil {
				return false, err
			}
		}

		added := 0
		for _, card := range p.Cards {
			if seen[card.ID] { // ads can move between pages while we read; keep each once
				continue
			}
			seen[card.ID] = true
			added++
			if !belongsTo(u, card) {
				res.Foreign++
				continue
			}
			res.Cards = append(res.Cards, card)
		}

		if len(p.Cards) < imot.PageSize || added == 0 { // short page or nothing new: that was the end
			return true, nil
		}
		if page >= maxPages {
			c.log.Warn("stopped at the page limit before the results ended", "unit", u.UnitKey, "pages", page)
			return false, nil
		}
	}
}

func (c *Crawler) search(ctx context.Context, u store.Unit, q imot.Query, page int, res *Result) (*imot.SearchPage, error) {
	q.Page = page
	p, err := c.imot.Search(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("crawler: %s page %d: %w", u.UnitKey, page, err)
	}
	res.Pages++
	return p, nil
}

// belongsTo checks the ad URL names the unit's area: paid ads sometimes show up
// in searches they don't match. "…-grad-sofiya-tsentar" or "…-grad-sofiya-tsentar-ul-…".
func belongsTo(u store.Unit, c imot.Card) bool {
	area := "-" + u.Region + "-" + u.Neighbourhood
	i := strings.Index(c.URL, area)
	if i < 0 {
		return false
	}
	rest := c.URL[i+len(area):]
	return rest == "" || rest[0] == '-' || rest[0] == '?' || rest[0] == '/'
}
