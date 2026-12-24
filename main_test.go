package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/encoding/charmap"

	"github.com/c0re-dump/property-crawler/store"
)

// TestEndToEnd runs the real program against a fake imot.bg built from the
// parser fixtures: catalog check, a full sweep, enrichment, then the API.
// It needs TEST_DATABASE_URL pointing at an empty, disposable database.
func TestEndToEnd(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatal(err)
	}
	pool.Close()

	site := httptest.NewServer(fakeImot(t))
	defer site.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(cfgPath, []byte(fmt.Sprintf(`
database_url = %q
[imot]
base_url = %q
request_delay = "1ms"
[[unit]]
deal = "prodazhbi"
region = "grad-sofiya"
neighbourhood = "tsentar"
type = "tristaen"
`, dbURL, site.URL)), 0o600)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, cmd := range [][]string{{"catalog"}, {"sweep", "-kind", "full"}, {"enrich", "-n", "50"}} {
		if err := runCommand(ctx, cmd[0], cmd[1:], cfgPath, log); err != nil {
			t.Fatalf("%v: %v", cmd, err)
		}
	}

	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := httptest.NewServer(handler(st, time.UTC, log))
	defer srv.Close()

	var units []store.UnitOverview
	getJSON(t, srv.URL+"/units", &units)
	if len(units) != 1 || units[0].ActiveAds != 21 || units[0].NotEnriched != 0 || units[0].LastFull.Status != "complete" {
		t.Errorf("units = %+v, last full = %+v", units, units[0].LastFull)
	}

	var res struct {
		Total    int             `json:"total"`
		Listings []store.Listing `json:"listings"`
	}
	getJSON(t, srv.URL+"/listings?features=Асансьор&build_type=Тухла&sort=-ppm2", &res)
	if res.Total != 21 { // every ad got the same (fixture) ad page, which has an elevator
		t.Errorf("filtered total = %d, want 21", res.Total)
	}
	getJSON(t, srv.URL+"/listings?max_price=300000&sort=price&limit=3", &res)
	if len(res.Listings) == 0 || *res.Listings[0].PriceEUR > 300000 {
		t.Errorf("price filter: %+v", res.Listings)
	}
	for i := 1; i < len(res.Listings); i++ {
		if *res.Listings[i].PriceEUR < *res.Listings[i-1].PriceEUR {
			t.Errorf("not sorted by price: %d before %d", *res.Listings[i-1].PriceEUR, *res.Listings[i].PriceEUR)
		}
	}

	var one store.ListingDetail
	getJSON(t, srv.URL+"/listings/1c179650094512642", &one)
	if one.Agency == nil || *one.Agency != "ЯВЛЕНА" || len(one.Photos) == 0 || len(one.PriceHistory) != 1 || len(one.Events) != 1 {
		t.Errorf("listing detail = %+v", one)
	}

	var events []store.Event
	getJSON(t, srv.URL+"/events?kind=new", &events)
	if len(events) != 21 {
		t.Errorf("events = %d, want 21", len(events))
	}

	resp, _ := http.Get(srv.URL + "/listings?sort=nonsense")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad sort: status %d", resp.StatusCode)
	}

	// posted_at comes from the ad ID: 1c 1796500945 12642
	if want := time.Unix(1796500945, 0); one.PostedAt == nil || !one.PostedAt.Equal(want) {
		t.Errorf("posted_at = %v, want %v", one.PostedAt, want)
	}

	// ---- the web page
	if n := rowsOn(t, srv.URL+"/", 200); n != 21 {
		t.Errorf("page shows %d ads, want 21", n)
	}
	// same parameters, same ads as the API, whether lists are repeated or comma-separated
	for _, q := range []string{
		"max_price=300000&sort=price", "build_type=Тухла&build_type=Панел&features=Асансьор", "build_type=Панел",
		"min_area=100&not_top_floor=true", "posted=1d", "posted=36500d", "status=removed", "private=true",
		"street=ул.+Алабин", "q=алабин", "q=няма-такава-дума", "q=100%25", "price_move=down", "price_move=up", "sort=change", "price_changed=30d&price_move=down",
	} {
		getJSON(t, srv.URL+"/listings?"+q, &res)
		if n := rowsOn(t, srv.URL+"/?"+q, 200); n != res.Total {
			t.Errorf("%s: page shows %d ads, API finds %d", q, n, res.Total)
		}
	}
	rowsOn(t, srv.URL+"/?page=99", 200)
	rowsOn(t, srv.URL+"/?posted=soon", 400)
	rowsOn(t, srv.URL+"/?sort=nonsense", 400)

	getJSON(t, srv.URL+"/listings?street=бул.+Княгиня+Мария+Луиза", &res)
	if res.Total != 2 {
		t.Errorf("street filter found %d ads, want 2", res.Total)
	}
	if body := getPage(t, srv.URL+"/", 200); !strings.Contains(body, "бул. Княгиня Мария Луиза (2)</option>") {
		t.Error("street drop-down lacks a counted street")
	}

	pool, err = pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// favourites: marked from the page, kept when the ad is taken down
	const fav = "1c179650094512642"
	star := func(id, on string, header http.Header, want int) {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/favourites/"+id, strings.NewReader("on="+on))
		req.Header = header.Clone()
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", "http://x//evil.example?sort=price")
		resp, err := http.DefaultTransport.RoundTrip(req) // doesn't follow redirects
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want || (want == 303 && resp.Header.Get("Location") != "/?sort=price") {
			t.Errorf("star %s: status %d, location %q", id, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	star(fav, "true", http.Header{"Sec-Fetch-Site": {"cross-site"}}, 403)
	if n := rowsOn(t, srv.URL+"/?favourites=true", 200); n != 0 {
		t.Error("another website could set a favourite")
	}
	star(fav, "true", http.Header{"Sec-Fetch-Site": {"same-origin"}}, 303)
	star("nope", "true", http.Header{}, 404)
	if _, err := pool.Exec(ctx, `UPDATE listings SET status = 'removed' WHERE id = $1`, fav); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{"favourites=true": 1, "favourites=true&status=active": 0, "favourites=true&status=removed": 1, "": 20} {
		if n := rowsOn(t, srv.URL+"/?"+q, 200); n != want {
			t.Errorf("%q: %d ads, want %d", q, n, want)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE listings SET status = 'active' WHERE id = $1`, fav); err != nil {
		t.Fatal(err)
	}
	star(fav, "false", http.Header{}, 303)
	if n := rowsOn(t, srv.URL+"/?favourites=true", 200); n != 0 {
		t.Errorf("still %d favourites", n)
	}

	// ads imot.bg marks as moved have their past prices, the others only what we saw
	getJSON(t, srv.URL+"/listings?status=all", &res)
	moved := 0
	for _, l := range res.Listings {
		switch {
		case l.Trend == nil && l.PrevPrice != nil:
			t.Errorf("%s: unmarked but has a previous price", l.ID)
		case l.Trend != nil && l.PriceEUR != nil:
			moved++
			if l.PrevPrice == nil || *l.PrevPrice != *l.PriceEUR+10000 || *l.PriceMove != "DOWN" {
				t.Errorf("%s: previous price %v, move %v", l.ID, l.PrevPrice, l.PriceMove)
			}
		}
	}
	if body := getPage(t, srv.URL+"/", 200); moved == 0 || strings.Count(body, "▼ 10\u00a0000") != moved {
		t.Errorf("%d ads moved, page shows %d", moved, strings.Count(body, "▼ 10\u00a0000"))
	}
	rowsOn(t, srv.URL+"/?price_move=sideways", 400)
	rowsOn(t, srv.URL+"/?price_changed=lately", 400)
	// 90 days ago higher, then on request, then the current price: changed when that last one appeared
	for _, c := range []struct {
		daysAgo, want int
	}{{3, 1}, {30, 0}} {
		const id = "1c178950006769798"
		if _, err := pool.Exec(ctx, `DELETE FROM price_history WHERE listing_id = $1`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO price_history (listing_id, observed_at, price_eur)
			SELECT id, now() - interval '90 days', price_eur + 20000 FROM listings WHERE id = $1
			UNION ALL SELECT id, now() - make_interval(days => $2 + 1), NULL FROM listings WHERE id = $1
			UNION ALL SELECT id, now() - make_interval(days => $2), price_eur FROM listings WHERE id = $1`, id, c.daysAgo); err != nil {
			t.Fatal(err)
		}
		getJSON(t, srv.URL+"/listings?price_changed=7d", &res)
		found := 0
		for _, l := range res.Listings {
			if l.ID == id {
				found++
			}
		}
		if found != c.want {
			t.Errorf("changed %d days ago: found %d in the last 7 days, want %d", c.daysAgo, found, c.want)
		}
	}
	// marked "down" by imot.bg, but its history repeats the same price: not a move
	getJSON(t, srv.URL+"/listings?price_move=down", &res)
	same, before := res.Listings[0].ID, res.Total
	if _, err := pool.Exec(ctx, `UPDATE price_history SET price_eur = (SELECT price_eur FROM listings WHERE id = $1) WHERE listing_id = $1`, same); err != nil {
		t.Fatal(err)
	}
	getJSON(t, srv.URL+"/listings?price_move=down", &res)
	if res.Total != before-1 {
		t.Errorf("unmoved ad still counts as down: %d, want %d", res.Total, before-1)
	}

	// a price change shows the old price crossed out
	if _, err := pool.Exec(ctx, `UPDATE listings SET price_eur = 400000 WHERE id = '1c179650094512642'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE price_history SET price_eur = 430000 WHERE listing_id = '1c179650094512642'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO price_history (listing_id, observed_at, price_eur) VALUES ('1c179650094512642', now() + interval '1 hour', 400000)`); err != nil {
		t.Fatal(err)
	}
	getJSON(t, srv.URL+"/listings", &res)
	withOld := 0
	for _, l := range res.Listings {
		if l.PrevPrice != nil {
			withOld++
		}
	}
	if body := getPage(t, srv.URL+"/", 200); strings.Count(body, "<s>") != withOld || !strings.Contains(body, "<s>430\u00a0000</s>") {
		t.Error("old price not shown")
	}
}

func getPage(t *testing.T, url string, status int) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		t.Fatalf("GET %s: %d, want %d", url, resp.StatusCode, status)
	}
	return string(b)
}

func rowsOn(t *testing.T, url string, status int) int {
	t.Helper()
	return strings.Count(getPage(t, url, status), `class="ad"`)
}

// fakeImot serves the fixtures: page 1 of the search, an empty page 2, the
// same ad page for every ad, and small category sitemaps.
func fakeImot(t *testing.T) http.Handler {
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("imot", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// the fixture is page 1 of a 114-result search trimmed to 21 ads; make it claim 21
	search := bytes.Replace(read("search_tsentar_tristaen.html"),
		[]byte(`name="srcena2" type="hidden" value="114"`), []byte(`name="srcena2" type="hidden" value="21"`), 1)
	ad := read("ad_private_elevator.html")
	empty := []byte(`<html><body><input type="hidden" name="srcena2" value="21"></body></html>`)

	var sitemap bytes.Buffer
	zw := gzip.NewWriter(&sitemap)
	zw.Write([]byte("<urlset><url><loc>https://www.imot.bg/obiavi/prodazhbi/grad-sofiya/tsentar/tristaen</loc></url>"))
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(zw, "<url><loc>https://www.imot.bg/obiavi/prodazhbi/grad-x/hood-%d/tristaen</loc></url>", i)
	}
	zw.Write([]byte("</urlset>"))
	zw.Close()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasPrefix(p, "/sitemap/"):
			w.Write(sitemap.Bytes())
		case p == "/obiavi/prodazhbi/grad-sofiya/tsentar/tristaen":
			w.Write(search)
		case strings.HasPrefix(p, "/obiavi/prodazhbi/grad-sofiya/tsentar/tristaen/p-"):
			w.Write(empty)
		case p == "/pcgi/subscript.cgi" && r.Method == http.MethodPost: // every ad dropped by 10 000 €
			now, _ := strconv.Atoi(r.FormValue("pr"))
			table := fmt.Sprintf(`<div>Дата и час</div><div>Промяна</div><div>Цена</div><div></div>`+
				`<div>Начало</div><div></div><div>%d €</div><div></div>`+
				`<div>18.12.2026г. в 16.20 ч.</div><div>- 10 000 €</div><div>%d €</div><div></div>`, now+10000, now)
			body, _ := json.Marshal(map[string]any{"result": 1, "table": table})
			body, _ = charmap.Windows1251.NewEncoder().Bytes(body)
			w.Write(body)
		case strings.HasPrefix(p, "/obiava-"):
			w.Write(ad)
		default:
			http.NotFound(w, r)
		}
	})
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, b)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
}
