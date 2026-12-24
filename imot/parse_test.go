package imot

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// Fixtures in testdata/ are real imot.bg pages, trimmed to the parts the parser
// reads and stored in windows-1251 like the site serves them. Phone numbers,
// private sellers' descriptions and contact blocks were replaced or removed.

func loadDoc(t *testing.T, name string) *goquery.Document {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseHTML(b)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func ip(n int) *int         { return &n }
func fp(f float64) *float64 { return &f }
func bp(b bool) *bool       { return &b }

func TestParseSearch(t *testing.T) {
	page, err := parseSearch(loadDoc(t, "search_tsentar_tristaen.html"))
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 114 {
		t.Errorf("Total = %d, want 114", page.Total)
	}
	if len(page.Cards) != 21 { // 22 boxes in the fixture, one is a news box ("item fakti")
		t.Fatalf("got %d cards, want 21", len(page.Cards))
	}

	tiers := map[Tier]int{}
	for _, c := range page.Cards {
		tiers[c.Tier]++
		if c.ID == "" || !strings.HasPrefix(c.URL, "https://www.imot.bg/obiava-"+c.ID+"-") {
			t.Errorf("card %q: bad URL %q", c.ID, c.URL)
		}
		if c.Location != "град София, Център" || c.Title != "Продава 3-СТАЕН" {
			t.Errorf("card %s: title/location = %q / %q", c.ID, c.Title, c.Location)
		}
		if c.PriceEUR == nil || c.AreaM2 == nil || c.Floor == nil || c.PhotoCount == nil {
			t.Errorf("card %s: missing price/area/floor/photos: %+v", c.ID, c)
		}
	}
	if want := (map[Tier]int{TierTop: 11, TierVIP: 9, TierRegular: 1}); !reflect.DeepEqual(tiers, want) {
		t.Errorf("tiers = %v, want %v", tiers, want)
	}

	byID := map[string]Card{}
	for _, c := range page.Cards {
		byID[c.ID] = c
	}

	// regular agency ad, under construction
	want := Card{
		ID:           "1c179650094512642",
		URL:          "https://www.imot.bg/obiava-1c179650094512642-prodava-tristaen-apartament-grad-sofiya-tsentar",
		Title:        "Продава 3-СТАЕН",
		Location:     "град София, Център",
		PriceEUR:     ip(385611),
		PriceText:    "385 611 €",
		Tier:         TierRegular,
		AreaM2:       fp(122),
		Floor:        ip(2),
		FloorsTotal:  ip(6),
		YearBuilt:    ip(2026),
		Construction: UnderConstruction,
		Heating:      HeatingTEC,
		Agency:       "ЯВЛЕНА",
		PhotoCount:   ip(5),
	}
	if got := byID[want.ID]; !reflect.DeepEqual(got, want) {
		t.Errorf("regular card:\n got  %+v\n want %+v", dump(got), dump(want))
	}

	// private seller (no agency block), TOP
	if c := byID["1c178950006769798"]; c.Agency != "" || c.Tier != TierTop || *c.PhotoCount != 9 {
		t.Errorf("private TOP card: %+v", dump(c))
	}
	// price going down
	if c := byID["1c179112599334188"]; c.Trend != "DOWN" {
		t.Errorf("trend = %q, want DOWN", c.Trend)
	}
	// ground floor, built, no year, no heating stated: "80 кв.м, Партер от 4, Въведен в експлоатация, ..."
	if c := byID["1c176641474390540"]; *c.Floor != 0 || *c.FloorsTotal != 4 || c.YearBuilt != nil || c.Construction != Built || c.Heating != "" {
		t.Errorf("ground floor card: %+v", dump(c))
	}
	// street before floor, local heating: "100 кв.м, ул. Св. Иван Рилски, 2-ри ет. от 5, Лок.отопл., Въведен в експлоатация, ..."
	if c := byID["1c178006604508553"]; *c.Floor != 2 || c.Heating != HeatingLocal {
		t.Errorf("street card: %+v", dump(c))
	}
	// year range keeps the first year: "Въведен в експлоатация 1930 - 1939 г."
	streets := map[string]int{}
	for _, c := range byID {
		streets[c.Street]++
	}
	if streets["бул. Княгиня Мария Луиза"] != 2 || streets["ул. Св. Иван Рилски"] != 1 || streets[""] == 0 || len(streets) != 9 {
		t.Errorf("streets = %v", streets)
	}
	if c := byID["1c177661239905503"]; c.YearBuilt == nil || *c.YearBuilt != 1930 {
		t.Errorf("year range card: %+v", dump(c))
	}
}

func TestParseEuro(t *testing.T) {
	for in, want := range map[string]*int{
		"252 350 €":          ip(252350),
		"1 500 000 €":        ip(1500000),
		"99 000 €":           ip(99000),
		"Цена при запитване": nil,
		"250 000 $":          nil,
		"":                   nil,
	} {
		if got := parseEuro(in); !reflect.DeepEqual(got, want) {
			t.Errorf("parseEuro(%q) = %v, want %v", in, deref(got), deref(want))
		}
	}
}

func TestParseAd(t *testing.T) {
	d, err := parseAd(loadDoc(t, "ad_agency_under_construction.html"))
	if err != nil {
		t.Fatal(err)
	}
	published := time.Date(2026, 12, 5, 22, 2, 0, 0, sofia)
	check(t, "price", *d.PriceEUR, 385611)
	check(t, "location", d.Location, "град София, Център")
	check(t, "build type", d.BuildType, "Тухла")
	check(t, "construction", d.Construction, UnderConstruction)
	check(t, "year", *d.YearBuilt, 2026)
	check(t, "gas", *d.Gas, false)
	check(t, "tec", *d.TEC, true)
	check(t, "private", *d.Private, false)
	check(t, "features", d.Features, []string{"Асансьор", "С гараж", "С паркинг", "Саниран"})
	check(t, "photos", len(d.Photos), 5)
	check(t, "published", d.PublishedAt.Equal(published), true)
	check(t, "edited", d.EditedAt, (*time.Time)(nil))
	check(t, "views", *d.Views, 14)
	check(t, "vat", d.VATNote, "Цената е с включено ДДС")
	check(t, "description", d.Description, "Примерен първи ред на описанието.\nВтори ред.\n\nТрети ред след празен ред.")
	check(t, "params", d.Params["Етаж"], "2-ри от 6")
	if !strings.HasPrefix(d.Photos[0], "https://imotstatic") {
		t.Errorf("photo URL %q", d.Photos[0])
	}

	d, err = parseAd(loadDoc(t, "ad_private_old_building.html"))
	if err != nil {
		t.Fatal(err)
	}
	check(t, "private", *d.Private, true)
	check(t, "street", d.Street, "ул. Св.Св.Кирил и Методий")
	check(t, "year range", *d.YearBuilt, 1930)
	check(t, "construction", d.Construction, Built)
	check(t, "edited", d.EditedAt.Equal(time.Date(2026, 12, 5, 10, 43, 0, 0, sofia)), true)
	check(t, "published", d.PublishedAt, (*time.Time)(nil))
	check(t, "features", d.Features, []string{"С гараж", "С паркинг", "Обзаведен"})
	check(t, "photos", len(d.Photos), 16)

	d, err = parseAd(loadDoc(t, "ad_private_elevator.html"))
	if err != nil {
		t.Fatal(err)
	}
	check(t, "gas not stated", d.Gas, (*bool)(nil))
	check(t, "features", d.Features, []string{"Асансьор"})
	check(t, "year", *d.YearBuilt, 2027)
}

func TestParseAdNotAnAd(t *testing.T) {
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader("<html><body><h1>imot.bg</h1></body></html>"))
	if _, err := parseAd(doc); err != ErrNotFound {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestQueryURL(t *testing.T) {
	q := Query{Deal: "prodazhbi", Region: "grad-sofiya", Neighbourhood: "tsentar", Type: "tristaen"}
	check(t, "plain", q.URL(), "https://www.imot.bg/obiavi/prodazhbi/grad-sofiya/tsentar/tristaen")
	q.Page, q.Sort = 3, 5
	check(t, "page+sort", q.URL(), "https://www.imot.bg/obiavi/prodazhbi/grad-sofiya/tsentar/tristaen/p-3?sort=5")
	q.Page, q.Sort, q.PriceMin, q.PriceMax = 1, 0, 100000, 200000
	check(t, "price", q.URL(), "https://www.imot.bg/obiavi/prodazhbi/grad-sofiya/tsentar/tristaen?price_max=200000&price_min=100000")
}

func check[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// dump shows pointer fields as values in test failures.
func dump(c Card) map[string]any {
	f := func(p *int) any { return deref(p) }
	area := any(nil)
	if c.AreaM2 != nil {
		area = *c.AreaM2
	}
	return map[string]any{
		"ID": c.ID, "Tier": c.Tier, "Price": f(c.PriceEUR), "PriceText": c.PriceText, "Trend": c.Trend,
		"Area": area, "Floor": f(c.Floor), "Of": f(c.FloorsTotal), "Year": f(c.YearBuilt),
		"Constr": c.Construction, "Heating": c.Heating, "Agency": c.Agency, "Photos": f(c.PhotoCount),
	}
}

// Ads without photos have no gallery caption; the seller type then comes from
// the contact block (markup copied from real pages, contact details removed).
func TestSellerTypeWithoutPhotos(t *testing.T) {
	const phone = `<div class="dealer2023 borderBox MB20"><div><span class="blockTitle">За контакт: </span><div class="phone MT0">0000000000</div>%s</div></div>`
	const agency = `<div class="dealer2023 borderBox MB20"><grid><div><div class="type">Агенция:</div><div class="name">ПРИМЕР</div></div></grid></div>`
	for name, c := range map[string]struct {
		contact string
		want    *bool
	}{
		"agency":     {fmt.Sprintf(phone, "") + agency, bp(false)},
		"private":    {fmt.Sprintf(phone, " /Частно лице/"), bp(true)},
		"not stated": {fmt.Sprintf(phone, ""), nil},
	} {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<html><body><div class="adParams"></div>` + c.contact + `</body></html>`))
		if err != nil {
			t.Fatal(err)
		}
		d, err := parseAd(doc)
		if err != nil {
			t.Fatal(err)
		}
		check(t, name, d.Private, c.want)
	}
}

func TestCardStreet(t *testing.T) {
	for info, want := range map[string]string{
		"101 кв.м, Ул. Бачо Киро, 2-ри ет. от 6, ТЕЦ":     "ул. Бачо Киро",
		"90 кв.м, бул.Витоша, 2-ри ет. от 6":              "бул. Витоша",
		"132 кв.м, Предгаров площад, 4-ти ет. от 7":       "Предгаров площад",
		"75 кв.м, 3-ти ет. от 4, ул. Алабин е наблизо":    "", // free text, not the street field
		"75 кв.м, Продава се апартамент до ул. Алабин":    "",
		"204 кв.м, Въведен в експлоатация 2021 г., текст": "",
	} {
		var c Card
		parseInfo(info, &c)
		check(t, info, c.Street, want)
	}
}

func TestParseHistory(t *testing.T) {
	// real response, with a price on request added at the end
	body := `{"table":"\n <div>Дата и час</div>\n <div>Промяна</div>\n <div>Цена</div>\n <div>&nbsp;</div>\n <div>Начало</div>\n <div>&nbsp;</div>\n <div> 388 000 €</div>\n <div><inf>Не се начислява ДДС</inf></div>\n <div>17.12.2026г. в 09.45 ч.</div>\n <div class=\"down\">- 8 000 €</div>\n <div> 380 000 €</div>\n <div><inf>Не се начислява ДДС</inf></div>\n <div>17.12.2026г. в 12.00 ч.</div>\n <div class=\"down\">- 380 000 €</div>\n <div> 0 €</div>\n <div></div>","result":1}`
	got, err := parseHistory([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []PastPrice{
		{PriceEUR: ip(388000)},
		{At: time.Date(2026, 12, 17, 9, 45, 0, 0, sofia), PriceEUR: ip(380000)},
		{At: time.Date(2026, 12, 17, 12, 0, 0, 0, sofia)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("history = %+v, want %+v", got, want)
	}
	for _, bad := range []string{`<html>`, `{"table":""}`, `{"table":"<div>a</div>"}`} {
		if _, err := parseHistory([]byte(bad)); err == nil {
			t.Errorf("no error for %q", bad)
		}
	}
}
