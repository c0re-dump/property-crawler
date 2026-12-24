package imot

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// AdDetails is what an ad's own page adds on top of its search card.
type AdDetails struct {
	PriceEUR     *int
	PriceText    string
	Location     string // "град София, Център"
	Street       string // "ул. Св.Св.Кирил и Методий", if given
	BuildType    string // "Тухла", "Панел", ... ("" if not stated)
	Construction ConstructionStatus
	YearBuilt    *int
	Gas          *bool
	TEC          *bool    // district heating ("ТЕЦ: ДА/НЕ")
	Features     []string // "Асансьор", "С паркинг", ... (build type is not repeated here)
	Description  string   // full text, line breaks kept
	Photos       []string // full-size photo URLs, in site order
	PublishedAt  *time.Time
	EditedAt     *time.Time
	Views        *int
	Private      *bool  // true = "Частно лице", false = "Агенция"
	VATNote      string // "Цената е с включено ДДС", "Не се начислява ДДС", ...
	// Params holds every label/value pair from the parameters box exactly as shown,
	// e.g. "Площ" → "118 m2", "Строителство" → "Тухла, Ще бъде въведен в експлоатация 2027 г."
	Params map[string]string
}

// buildTypes are the construction types the site lists; on the ad page they
// appear both under "Строителство" and as the first "Особености" item.
var buildTypes = map[string]bool{
	"Панел": true, "Тухла": true, "ЕПК": true, "ПК": true, "Гредоред": true, "Сглобяема конструкция": true,
}

// Ad downloads an ad's own page. A missing ad gives ErrNotFound.
func (c *Client) Ad(ctx context.Context, adURL string) (*AdDetails, error) {
	doc, err := c.getHTML(ctx, adURL)
	if err != nil {
		return nil, err
	}
	return parseAd(doc)
}

func parseAd(doc *goquery.Document) (*AdDetails, error) {
	// A taken-down ad tends to land on another page (e.g. the home page) with 200 OK.
	if doc.Find("div.adParams").Length() == 0 && doc.Find("div.advHeader").Length() == 0 {
		return nil, ErrNotFound
	}
	d := &AdDetails{Params: map[string]string{}}

	loc := doc.Find("div.advHeader .location").First()
	d.Street = CleanStreet(loc.Find("div").First().Text())
	locOnly := loc.Clone()
	locOnly.Find("div").Remove()
	d.Location = clean(locOnly.Text())

	price := doc.Find("div.adPrice").First()
	d.PriceText = clean(price.Find(".cena").First().Text())
	d.PriceEUR = parseEuro(d.PriceText)
	price.Find(".price > div").Each(func(_ int, s *goquery.Selection) {
		if t := clean(s.Text()); strings.Contains(t, "ДДС") {
			d.VATNote = t
		}
	})
	price.Find(".info div").Each(func(_ int, s *goquery.Selection) {
		t := clean(s.Text())
		switch {
		case strings.HasPrefix(t, "Публикувана"):
			d.PublishedAt = parseBGTime(t)
		case strings.HasPrefix(t, "Коригирана"):
			d.EditedAt = parseBGTime(t)
		}
	})
	d.Views = firstInt(price.Find(".info span").First().Text())

	// <div>Етаж:<br/><strong>10-ти от 11</strong></div>
	doc.Find("div.adParams > div").Each(func(_ int, s *goquery.Selection) {
		label, value, ok := strings.Cut(clean(s.Text()), ":")
		if !ok {
			return
		}
		label, value = strings.TrimSpace(label), strings.TrimSpace(value)
		d.Params[label] = value
		switch normLabel(label) {
		case "газ":
			d.Gas = yesNo(value)
		case "тец":
			d.TEC = yesNo(value)
		case "строителство":
			parseConstruction(value, d)
		}
	})

	d.Private = sellerIsPrivate(doc)

	doc.Find("div.carExtri .items > div").Each(func(_ int, s *goquery.Selection) {
		f := clean(s.Text())
		switch {
		case f == "":
		case buildTypes[f]:
			if d.BuildType == "" {
				d.BuildType = f
			}
		default:
			d.Features = append(d.Features, f)
		}
	})

	d.Description = textWithBreaks(doc.Find("div.moreInfo div.text").First())

	seen := map[string]bool{}
	doc.Find("#owlcarousel img").Each(func(_ int, s *goquery.Selection) {
		src, ok := s.Attr("data-src")
		if !ok {
			src, ok = s.Attr("src")
		}
		if ok && src != "" && !seen[src] {
			seen[src] = true
			d.Photos = append(d.Photos, absURL(src))
		}
	})
	if len(d.Photos) == 0 {
		if og, ok := doc.Find(`meta[property="og:image"]`).Attr("content"); ok && og != "" {
			d.Photos = []string{absURL(og)}
		}
	}
	return d, nil
}

// sellerIsPrivate tells a private seller (true) from an agency (false). The
// gallery caption states it, but ads without photos have no gallery, so fall
// back to the contact block. nil = the page doesn't say.
func sellerIsPrivate(doc *goquery.Document) *bool {
	private, agency := true, false

	caption := clean(doc.Find("div.params").First().Text())
	switch {
	case strings.Contains(caption, "Частно лице"):
		return &private
	case strings.Contains(caption, "Агенция"):
		return &agency
	}

	contact := doc.Find("div.dealer2023")
	switch {
	case strings.HasPrefix(clean(contact.Find(".type").First().Text()), "Агенция"):
		return &agency
	case strings.Contains(clean(contact.Text()), "/Частно лице/"):
		return &private
	}
	return nil
}

// "Тухла, Ще бъде въведен в експлоатация 2027 г." or "Въведен в експлоатация 1930 - 1939 г."
func parseConstruction(v string, d *AdDetails) {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		switch {
		case buildTypes[part]:
			d.BuildType = part
		case reConstruction.MatchString(part):
			m := reConstruction.FindStringSubmatch(part)
			if m[1] == "Въведен" {
				d.Construction = Built
			} else {
				d.Construction = UnderConstruction
			}
			d.YearBuilt = atoiPtr(m[2])
		}
	}
}

// normLabel lower-cases a label and maps Latin look-alike letters to Cyrillic
// (the site writes "ТEЦ" with a Latin E).
func normLabel(s string) string {
	return strings.ToLower(strings.NewReplacer("E", "Е", "T", "Т", "e", "е").Replace(s))
}

func yesNo(v string) *bool {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "ДА":
		t := true
		return &t
	case "НЕ":
		f := false
		return &f
	}
	return nil
}

// textWithBreaks returns an element's text with <br> turned into newlines.
func textWithBreaks(s *goquery.Selection) string {
	var b strings.Builder
	var walk func(*goquery.Selection)
	walk = func(sel *goquery.Selection) {
		sel.Contents().Each(func(_ int, n *goquery.Selection) {
			switch {
			case goquery.NodeName(n) == "br":
				b.WriteString("\n")
			case goquery.NodeName(n) == "#text":
				b.WriteString(n.Text())
			default:
				walk(n)
			}
		})
	}
	walk(s)
	lines := strings.Split(b.String(), "\n")
	for i, l := range lines {
		lines[i] = clean(l)
	}
	return strings.TrimSpace(reBlankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

var (
	sofia, _     = time.LoadLocation("Europe/Sofia")
	reBlankLines = regexp.MustCompile(`\n{3,}`)
	reBGTime     = regexp.MustCompile(`в (\d{1,2}):(\d{2}) на (\d{1,2}) ([а-я]+),? (\d{4})`)
	bgMonths     = map[string]time.Month{
		"януари": 1, "февруари": 2, "март": 3, "април": 4, "май": 5, "юни": 6,
		"юли": 7, "август": 8, "септември": 9, "октомври": 10, "ноември": 11, "декември": 12,
	}
)

// parseBGTime reads "Публикувана в 22:02 на 5 декември, 2026 год." (Sofia time).
func parseBGTime(s string) *time.Time {
	m := reBGTime.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	month, ok := bgMonths[m[4]]
	if !ok {
		return nil
	}
	hh, _ := strconv.Atoi(m[1])
	mm, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	year, _ := strconv.Atoi(m[5])
	loc := sofia
	if loc == nil {
		loc = time.FixedZone("EET", 2*3600)
	}
	t := time.Date(year, month, day, hh, mm, 0, 0, loc)
	return &t
}
