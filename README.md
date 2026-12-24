# property-crawler

Tracks imot.bg listings for a few chosen searches ("units") and keeps their
history in PostgreSQL: new ads, price changes, ads taken down and ads that come
back. A web page (and a small JSON API) searches and sorts the stored ads.

imot.bg has no API or RSS feed, so this reads the same HTML pages a browser does,
slowly (one request every 1.5 s by default).

## How it works

A **unit** is one deal + region + neighbourhood + property type, written with
the Latin slugs from imot.bg's search URLs, e.g.
`prodazhbi / grad-sofiya / tsentar / tristaen` (3-room flats for sale in Sofia, Център).
Every ad belongs to exactly one unit.

| what | when | reads | finds |
|---|---|---|---|
| quick sweep | every `quick_every` (45m) | the unit's "last 3 days" list (`sort=5`), all pages | new ads, recent price changes |
| full sweep | at `full_at` times (06:00) | every results page of the unit | every current price; ads taken down |
| enrichment | whenever nothing else is due | each ad's own page, once | build type, features, gas, description, photos, publish date |
| price history | for ads imot.bg marks as moved up or down, and after a price change | the ad's own price history | every earlier price, back to the day it was posted |
| catalog | weekly | imot.bg's category sitemaps | which units exist (config check) |

Rules worth knowing:

- An ad is marked **removed** only after **two complete full sweeps in a row**
  didn't see it. A sweep that failed, stopped early, or saw under 90% of the ads
  the site reported doesn't count.
- If a unit is over imot.bg's 1001-result cap, the full sweep reads it in price
  ranges. Ads with no euro price ("Цена при запитване") can't be found that way,
  so they're never marked removed for such units.
- When an ad's price changes, its page is fetched again (the text may have changed too).
- Paid ads sometimes appear in searches for other areas; cards whose URL names
  another neighbourhood are dropped.
- Sweeps always run before enrichment; everything runs in one loop, one request at a time.

## Layout

```
main.go        wiring + commands (run, migrate, sweep, enrich, catalog)
config/        config.toml → structs, validation
imot/          the only code that talks to imot.bg: HTTP client, search page and ad page parsers
crawler/       one sweep of one unit → all its ad cards (paging, 1001-cap splitting)
tracker/       cards vs database → new ads, price changes, removed, reappeared
enricher/      fills in details from ad pages
scheduler/     decides what's due and runs it
store/         all SQL (PostgreSQL via pgx)
api/           read-only JSON API, and the search parameters it shares with web/
web/           the page for browsing ads (server-rendered HTML)
catalog/       valid search paths from imot.bg's sitemaps
migrations/    SQL schema (goose), embedded in the binary
```

## Running locally

Needs Go 1.26+ (Go downloads it automatically if yours is older) and PostgreSQL 15+.

```sh
# a throwaway PostgreSQL, if you don't have one
docker run -d --name crawler-db -p 5432:5432 \
  -e POSTGRES_USER=crawler -e POSTGRES_PASSWORD=crawler -e POSTGRES_DB=crawler postgres:16

cp config.example.toml config.toml      # then edit the units
go run . catalog                        # download the catalog and check your units exist
go run . sweep -kind full               # one full sweep of every unit, then exit
go run . enrich -n 20                   # fetch details for 20 ads, then exit
go run . run                            # the real thing: schedule + web page and API on :8080
```

Add `-v` to log every request. imot.bg blocks datacenter IPs (Cloudflare);
from a home connection it works. `imot.proxy` in the config sends all requests
through an HTTP proxy, e.g. at home over a tunnel.

## Web page

Open <http://localhost:8080/>: a table of ads with filters beside it. Click a
column to sort, click a row to open the ad on imot.bg, click the star to keep it
as a favourite. "Favourites only" includes ads that were taken down since. The address holds the
whole search, so it can be bookmarked; it takes the same parameters as
`/listings` below, plus `page`.

"Posted" is when the ad was first posted on imot.bg, read from its ID. An ad
that is taken down and posted again gets a new ID, so it looks new. Build type,
features, seller and description are only known once the ad's own page has been
read. "Street" is imot.bg's own street field, which most ads leave empty; the text
search also finds streets that are only mentioned in the description.

## API

```
GET /units                         units, ad counts, last quick/full sweep
GET /listings?…                    search (below); returns {"total": n, "listings": [...]}
GET /listings/{id}                 one ad + description, photos, price history, events
GET /events?unit=1&kind=new,price_change&since=2026-12-01&limit=100
GET /healthz
```

`/listings` filters, all optional:
`unit=1,2` · `status=active|removed|all` · `min_price` `max_price` · `min_ppm2` `max_ppm2` ·
`min_area` `max_area` · `min_floor` `max_floor` · `not_top_floor=true` · `min_year` `max_year` ·
`construction=built|under_construction` · `heating=tec|local` · `build_type=Тухла,Панел` (any) ·
`features=Асансьор,С паркинг` (all) · `private=true|false` · `street=бул. Витоша` (any) · `favourites=true` · `price_move=down|up` · `price_changed=7d` (in the last 7 days) · `q=Витоша` (all words, in street or description) · `tier=TOP,VIP,regular` ·
`since=2026-12-01` (first seen) · `posted=7d` (posted in the last 7 days) · `sort=price|-price|ppm2|-ppm2|area|-area|floor|-floor|year|-year|first_seen|-first_seen|change|-change|posted|-posted|published|-published` ·
`limit` (≤500) · `offset`

```sh
curl 'localhost:8080/listings?max_price=350000&min_area=90&build_type=Тухла&features=Асансьор&sort=ppm2'
```

## Tests

```sh
go test ./...                                    # parsers, crawler, scheduler, tracker rules
TEST_DATABASE_URL='postgres://crawler:crawler@localhost:5432/crawler_test?sslmode=disable' \
  go test -p 1 ./...                             # + database lifecycle and end-to-end tests
```

The database tests **drop everything** in that database: point them at a scratch one.
`imot/testdata/` holds real imot.bg pages trimmed to what the parsers read, with
phone numbers, private sellers' texts and contact blocks removed.
