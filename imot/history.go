package imot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/encoding/charmap"
)

// PastPrice is one line of an ad's price history on imot.bg.
type PastPrice struct {
	At       time.Time // zero for the first line: the price the ad started with
	PriceEUR *int      // nil = price on request
}

// PriceHistory fetches every price an ad has had, oldest first: what the site's
// "Покажи история на цената" button shows. Old prices in leva come converted to
// euro. current is the ad's price now; the button sends it along, so we do too.
func (c *Client) PriceHistory(ctx context.Context, id string, current *int) ([]PastPrice, error) {
	price := 0
	if current != nil {
		price = *current
	}
	body, err := c.fetch(ctx, "/pcgi/subscript.cgi", url.Values{
		"act": {"3"}, "ida": {id}, "pr": {strconv.Itoa(price)}, "cr": {"EUR"}, "mode": {"1"},
	})
	if err != nil {
		return nil, err
	}
	utf8, err := charmap.Windows1251.NewDecoder().Bytes(body)
	if err != nil {
		return nil, fmt.Errorf("imot: decoding cp1251: %w", err)
	}
	return parseHistory(utf8)
}

var reHistoryTime = regexp.MustCompile(`^(\d{2}\.\d{2}\.\d{4})г\. в (\d{2}\.\d{2}) ч\.$`)

// parseHistory reads {"table": "<div>…"}: a flat list of divs, four per line
// (time, change, price, VAT note), the first line being the headings.
func parseHistory(body []byte) ([]PastPrice, error) {
	var resp struct {
		Table string `json:"table"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("imot: price history: %w", err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(resp.Table))
	if err != nil {
		return nil, err
	}
	cells := doc.Find("body").ChildrenFiltered("div").Map(func(_ int, s *goquery.Selection) string { return clean(s.Text()) })
	if len(cells) < 8 || len(cells)%4 != 0 || cells[2] != "Цена" || cells[4] != "Начало" {
		return nil, errors.New("imot: price history has an unexpected layout")
	}
	loc := sofia
	if loc == nil {
		loc = time.UTC
	}
	var out []PastPrice
	for i := 4; i < len(cells); i += 4 {
		p := PastPrice{PriceEUR: parseEuro(cells[i+2])}
		if p.PriceEUR == nil {
			return nil, fmt.Errorf("imot: price history: unexpected price %q", cells[i+2])
		}
		if *p.PriceEUR == 0 {
			p.PriceEUR = nil
		}
		if i > 4 {
			m := reHistoryTime.FindStringSubmatch(cells[i])
			if m == nil {
				return nil, fmt.Errorf("imot: price history: unexpected time %q", cells[i])
			}
			if p.At, err = time.ParseInLocation("02.01.2006 15.04", m[1]+" "+m[2], loc); err != nil {
				return nil, err
			}
		}
		out = append(out, p)
	}
	return out, nil
}
