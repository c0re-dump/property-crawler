package web

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/c0re-dump/property-crawler/store"
)

// change is what the page shows about an ad's last price change.
type change struct {
	Down    bool
	Amount  string     // "30 000"; "" if only the direction is known
	Percent string     // "−7%"
	At      *time.Time // when it changed
	Overall string     // "−10 000 overall", if there was more than one change
	History string     // every known price, one per line, for the tooltip
}

func priceChange(l store.Listing, past []store.PricePoint, loc *time.Location) *change {
	if l.PriceMove == nil {
		return nil
	}
	c := &change{Down: *l.PriceMove == "DOWN"}
	if l.PriceEUR == nil || l.PrevPrice == nil {
		c.History = "Marked by imot.bg; the amount isn't known"
		return c
	}
	diff := *l.PriceEUR - *l.PrevPrice
	c.Amount = money(max(diff, -diff))
	c.Percent = percent(diff, *l.PrevPrice)

	var lines []string
	for i, p := range past {
		price := "on request"
		if p.PriceEUR != nil {
			price = money(*p.PriceEUR) + " €"
		}
		lines = append(lines, p.At.In(loc).Format("2 Jan 2006")+": "+price)
		// the change we show is the one that followed the last different price
		if i > 0 && past[i-1].PriceEUR != nil && *past[i-1].PriceEUR == *l.PrevPrice {
			c.At = &past[i].At
		}
	}
	c.History = strings.Join(lines, "\n")
	if l.FirstPrice != nil && len(past) > 2 {
		c.Overall = signed(*l.PriceEUR-*l.FirstPrice) + " overall"
	}
	return c
}

func signed(n int) string {
	switch {
	case n < 0:
		return "−" + money(-n)
	case n > 0:
		return "+" + money(n)
	}
	return "0"
}

func percent(diff, from int) string {
	if from == 0 {
		return ""
	}
	p := math.Abs(float64(diff) / float64(from) * 100)
	s := fmt.Sprintf("%.0f%%", p)
	if p < 1 {
		s = fmt.Sprintf("%.1f%%", p)
	}
	if diff < 0 {
		return "−" + s
	}
	return "+" + s
}
