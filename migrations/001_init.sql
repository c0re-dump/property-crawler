-- +goose Up

-- What we track: one region + one neighbourhood + one property type + sale/rent.
-- Rows are created from config.toml on startup; units removed from the config
-- are kept but set inactive, so their history stays.
CREATE TABLE units (
    id            bigserial PRIMARY KEY,
    deal          text NOT NULL CHECK (deal IN ('prodazhbi', 'naemi')),
    region        text NOT NULL,                 -- 'grad-sofiya'
    neighbourhood text NOT NULL,                 -- 'tsentar'
    prop_type     text NOT NULL,                 -- 'tristaen'
    active        boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (deal, region, neighbourhood, prop_type)
);

-- One row per imot.bg ad, holding its latest known state.
CREATE TABLE listings (
    id                  text PRIMARY KEY,        -- '1c179553085440604'
    unit_id             bigint NOT NULL REFERENCES units ON DELETE CASCADE,
    url                 text NOT NULL,
    title               text NOT NULL,           -- 'Продава 3-СТАЕН'
    location            text NOT NULL,           -- 'град София, Център'

    -- from the search results card (refreshed on every sweep)
    price_eur           integer,                 -- NULL = no euro price ("Цена при запитване")
    price_text          text NOT NULL,           -- as shown on the site
    area_m2             numeric(8,2),
    price_per_m2        numeric(10,2) GENERATED ALWAYS AS (price_eur / NULLIF(area_m2, 0)) STORED,
    floor               smallint,                -- 0 = ground floor (партер)
    floors_total        smallint,
    year_built          smallint,                -- first year if the site gives a range ("1930 - 1939")
    construction_status text CHECK (construction_status IN ('built', 'under_construction')),
    heating             text CHECK (heating IN ('tec', 'local')),  -- ТЕЦ / Лок.отопл., NULL = not stated
    tier                text NOT NULL CHECK (tier IN ('BEST', 'TOP', 'VIP', 'regular')),
    trend               text CHECK (trend IN ('UP', 'DOWN')),
    agency              text,                    -- NULL = private seller
    photo_count         smallint,

    -- lifecycle
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'removed')),
    first_seen_at       timestamptz NOT NULL,
    last_seen_at        timestamptz NOT NULL,
    removed_at          timestamptz,
    missed_full_sweeps  smallint NOT NULL DEFAULT 0, -- complete full sweeps in a row that didn't see it

    -- from the ad's own page (filled in by the enricher)
    build_type          text,                    -- 'Тухла', 'Панел', 'ЕПК', ...
    gas                 boolean,
    features            text[],                  -- {'Асансьор','С паркинг'}
    description         text,
    photos              text[],
    published_at        timestamptz,             -- "Публикувана в ..."
    edited_at           timestamptz,             -- "Коригирана в ..."
    views               integer,
    private_seller      boolean,
    details             jsonb,                   -- every label/value from the ad page, as shown
    enriched_at         timestamptz,             -- NULL = needs (re-)enrichment
    enrich_attempts     smallint NOT NULL DEFAULT 0,
    enrich_error        text
);

-- One row per crawl run.
CREATE TABLE sweeps (
    id            bigserial PRIMARY KEY,
    unit_id       bigint NOT NULL REFERENCES units ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('full', 'quick')),
    status        text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'complete', 'incomplete', 'failed')),
    started_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    pages         integer NOT NULL DEFAULT 0,
    expected      integer,                       -- result count reported by the site
    seen          integer NOT NULL DEFAULT 0,
    new_count     integer NOT NULL DEFAULT 0,
    price_changes integer NOT NULL DEFAULT 0,
    removed       integer NOT NULL DEFAULT 0,
    reappeared    integer NOT NULL DEFAULT 0,
    error         text
);

-- Every price we've seen for an ad: one row when first seen, then one per change.
CREATE TABLE price_history (
    listing_id    text NOT NULL REFERENCES listings ON DELETE CASCADE,
    observed_at   timestamptz NOT NULL,
    price_eur     integer,                       -- NULL = no euro price
    sweep_id      bigint REFERENCES sweeps ON DELETE SET NULL,
    PRIMARY KEY (listing_id, observed_at)
);

-- Change log; RSS and alerts will read from this later.
CREATE TABLE events (
    id            bigserial PRIMARY KEY,
    at            timestamptz NOT NULL DEFAULT now(),
    kind          text NOT NULL CHECK (kind IN ('new', 'price_change', 'removed', 'reappeared')),
    listing_id    text NOT NULL REFERENCES listings ON DELETE CASCADE,
    unit_id       bigint REFERENCES units ON DELETE SET NULL,
    sweep_id      bigint REFERENCES sweeps ON DELETE SET NULL,
    old_price     integer,
    new_price     integer
);

-- Valid search paths from imot.bg's category sitemaps; used to check config units.
CREATE TABLE catalog_paths (
    path          text PRIMARY KEY,              -- 'prodazhbi/grad-sofiya/tsentar/tristaen'
    fetched_at    timestamptz NOT NULL
);

CREATE INDEX listings_unit_active  ON listings (unit_id) WHERE status = 'active';
CREATE INDEX listings_active_price ON listings (price_eur) WHERE status = 'active';
CREATE INDEX listings_active_ppm2  ON listings (price_per_m2) WHERE status = 'active';
CREATE INDEX listings_to_enrich    ON listings (first_seen_at DESC) WHERE enriched_at IS NULL AND status = 'active';
CREATE INDEX sweeps_unit_started   ON sweeps (unit_id, started_at DESC);
CREATE INDEX events_at             ON events (at DESC);
CREATE INDEX events_unit_at        ON events (unit_id, at DESC);

-- +goose Down
DROP TABLE catalog_paths;
DROP TABLE events;
DROP TABLE price_history;
DROP TABLE sweeps;
DROP TABLE listings;
DROP TABLE units;
