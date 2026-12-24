package imot

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// PageSize is how many ads imot.bg shows per results page.
const PageSize = 40

// ResultCap is the most results imot.bg will ever report for one search.
// A search that reports this many was truncated.
const ResultCap = 1001

type Tier string

const (
	TierBest    Tier = "BEST"
	TierTop     Tier = "TOP"
	TierVIP     Tier = "VIP"
	TierRegular Tier = "regular"
)

type ConstructionStatus string

const (
	Built             ConstructionStatus = "built"              // "Въведен в експлоатация"
	UnderConstruction ConstructionStatus = "under_construction" // "Ще бъде въведен в експлоатация"
)

type Heating string

const (
	HeatingTEC   Heating = "tec"   // "ТЕЦ" (district heating)
	HeatingLocal Heating = "local" // "Лок.отопл."
)

// Card is one ad as shown on a search results page.
type Card struct {
	ID           string // "1c179553085440604"
	URL          string
	Title        string // "Продава 3-СТАЕН"
	Location     string // "град София, Център"
	Street       string // "ул. Алабин"; "" if not given (most ads)
	PriceEUR     *int   // nil = no euro price ("Цена при запитване")
	PriceText    string // as shown: "715 000 €"
	Trend        string // "", "UP", "DOWN"
	Tier         Tier
	AreaM2       *float64
	Floor        *int // 0 = ground floor
	FloorsTotal  *int
	YearBuilt    *int               // first year if a range is given ("1930 - 1939 г.")
	Construction ConstructionStatus // "" if not stated
	Heating      Heating            // "" if not stated
	Agency       string             // "" = private seller
	PhotoCount   *int
}

// Query is one search on imot.bg.
type Query struct {
	Deal          string // "prodazhbi" or "naemi"
	Region        string // "grad-sofiya"
	Neighbourhood string // "tsentar"
	Type          string // "tristaen"
	Sort          int    // 0 = site default; 2 = newest; 5 = newest from the last 3 days
	Page          int    // 1-based; 0 and 1 both mean the first page
	PriceMin      int    // 0 = not set (used only to split searches over the 1001 cap)
	PriceMax      int    // 0 = not set
}

func (q Query) URL() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s/obiavi/%s/%s/%s/%s", BaseURL, q.Deal, q.Region, q.Neighbourhood, q.Type)
	if q.Page > 1 {
		fmt.Fprintf(&b, "/p-%d", q.Page)
	}
	v := url.Values{}
	if q.PriceMin > 0 {
		v.Set("price_min", strconv.Itoa(q.PriceMin))
	}
	if q.PriceMax > 0 {
		v.Set("price_max", strconv.Itoa(q.PriceMax))
	}
	if q.Sort > 0 {
		v.Set("sort", strconv.Itoa(q.Sort))
	}
	if len(v) > 0 {
		b.WriteString("?" + v.Encode())
	}
	return b.String()
}

// SearchPage is one parsed results page.
type SearchPage struct {
	Total int // results the site reports for the whole search (hidden field "srcena2"); -1 if missing
	Cards []Card
}

// Search downloads one results page and turns it into cards.
func (c *Client) Search(ctx context.Context, q Query) (*SearchPage, error) {
	doc, err := c.getHTML(ctx, q.URL())
	if err != nil {
		return nil, err
	}
	return parseSearch(doc)
}

// parseSearch finds every ad box on a results page and turns each into a Card.
func parseSearch(doc *goquery.Document) (*SearchPage, error) {
	page := &SearchPage{Total: -1}

	// <input type="hidden" name="srcena2" value="883"> = total number of results
	if v, ok := doc.Find(`input[name="srcena2"]`).Attr("value"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			page.Total = n
		}
	}

	// every ad is <div class="item TOP " id="ida1c178392242988942">;
	// boxes without an "ida" id (e.g. class "item fakti") are news/ads, not listings
	var parseErr error
	doc.Find(`div.item[id^="ida"]`).Each(func(_ int, s *goquery.Selection) {
		card, err := parseCard(s)
		if err != nil {
			if parseErr == nil {
				parseErr = err
			}
			return
		}
		page.Cards = append(page.Cards, card)
	})
	if parseErr != nil {
		return page, parseErr
	}
	if page.Total > 0 && len(page.Cards) == 0 {
		return page, fmt.Errorf("imot: page reports %d results but no ad cards were found; has the markup changed?", page.Total)
	}
	return page, nil
}

// parseCard reads one ad box.
func parseCard(s *goquery.Selection) (Card, error) {
	id, _ := s.Attr("id")
	card := Card{
		ID:   strings.TrimPrefix(id, "ida"),
		Tier: tierOf(s),
	}

	link := s.Find("a.title").First()
	href, ok := link.Attr("href")
	if !ok || card.ID == "" {
		return card, fmt.Errorf("imot: ad card %q has no id or title link", id)
	}
	card.URL = absURL(href)
	card.Location = clean(link.Find("location").Text())
	title := link.Clone()
	title.Find("location").Remove()
	card.Title = clean(title.Text())

	price := s.Find("div.price").First()
	card.PriceText = clean(price.Find("div").First().Text())
	card.PriceEUR = parseEuro(card.PriceText)
	switch {
	case price.HasClass("UP"):
		card.Trend = "UP"
	case price.HasClass("DOWN"):
		card.Trend = "DOWN"
	}

	parseInfo(clean(s.Find("div.info").First().Text()), &card)
	card.Agency = clean(s.Find(".seller .name").First().Text())
	card.PhotoCount = firstInt(s.Find("a.photos strong").First().Text()) // "и 9 снимки" = 9 photos in total
	return card, nil
}

func tierOf(s *goquery.Selection) Tier {
	for _, t := range []Tier{TierBest, TierTop, TierVIP} {
		if s.HasClass(string(t)) {
			return t
		}
	}
	return TierRegular
}

var (
	reArea         = regexp.MustCompile(`^(\d+(?:[.,]\d+)?)\s*кв\.м$`)
	reFloor        = regexp.MustCompile(`^(\d+)-[а-я]+\s*ет\.(?:\s*от\s*(\d+))?$`)
	reStreet       = regexp.MustCompile(`(?i)^(?:ул|бул|пл)\.|площад|^(?:улица|булевард) `)
	reStreetPrefix = regexp.MustCompile(`(?i)^(ул|бул|пл)\.\s*`)
	reGround       = regexp.MustCompile(`^Партер(?:\s*от\s*(\d+))?$`)
	reConstruction = regexp.MustCompile(`^(Ще бъде въведен|Въведен) в експлоатация(?:\s+(\d{4})(?:\s*-\s*\d{4})?\s*г\.)?$`)
)

// parseInfo reads the structured start of the card's info line, e.g.
//
//	"128 кв.м, ул. Алабин, 6-ти ет. от 7, ТЕЦ, Въведен в експлоатация 2016 г., <free text>..."
//
// It stops at the construction part (always the last structured item) or after
// a few items, so words in the free-text description are not mistaken for data.
func parseInfo(info string, c *Card) {
	parts := strings.Split(info, ",")
	for i, p := range parts {
		if i >= 6 {
			return
		}
		p = strings.TrimSpace(p)
		switch {
		case reArea.MatchString(p):
			m := reArea.FindStringSubmatch(p)
			if f, err := strconv.ParseFloat(strings.Replace(m[1], ",", ".", 1), 64); err == nil {
				c.AreaM2 = &f
			}
		case reFloor.MatchString(p):
			m := reFloor.FindStringSubmatch(p)
			c.Floor = atoiPtr(m[1])
			c.FloorsTotal = atoiPtr(m[2])
		case reGround.MatchString(p):
			m := reGround.FindStringSubmatch(p)
			zero := 0
			c.Floor = &zero
			c.FloorsTotal = atoiPtr(m[1])
		case p == "ТЕЦ" || p == "TEЦ" || p == "ТEЦ": // the site mixes Cyrillic and Latin "Е"
			c.Heating = HeatingTEC
		case strings.HasPrefix(p, "Лок.отопл"):
			c.Heating = HeatingLocal
		case reConstruction.MatchString(p):
			m := reConstruction.FindStringSubmatch(p)
			if m[1] == "Въведен" {
				c.Construction = Built
			} else {
				c.Construction = UnderConstruction
			}
			c.YearBuilt = atoiPtr(m[2])
			return
		case i == 1 && reStreet.MatchString(p): // only right after the area; later it's free text
			c.Street = CleanStreet(p)
		}
	}
}

// CleanStreet makes the same street read the same: "Ул.Бачо Киро" → "ул. Бачо Киро".
func CleanStreet(s string) string {
	s = clean(s)
	if m := reStreetPrefix.FindStringSubmatch(s); m != nil {
		return strings.ToLower(m[1]) + ". " + s[len(m[0]):]
	}
	return s
}

// parseEuro turns "252 350 €" into 252350. Anything without a euro amount
// ("Цена при запитване", another currency) gives nil.
func parseEuro(text string) *int {
	i := strings.Index(text, "€")
	if i < 0 {
		return nil
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, text[:i])
	if digits == "" {
		return nil
	}
	return atoiPtr(digits)
}

func absURL(href string) string {
	switch {
	case strings.HasPrefix(href, "//"):
		return "https:" + href
	case strings.HasPrefix(href, "/"):
		return BaseURL + href
	default:
		return href
	}
}

var reInt = regexp.MustCompile(`\d+`)

func firstInt(s string) *int {
	return atoiPtr(reInt.FindString(s))
}

func atoiPtr(s string) *int {
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}
	return &n
}

// clean collapses whitespace (including non-breaking spaces) and trims.
func clean(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, " ", " ")), " ")
}
