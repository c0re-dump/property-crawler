-- +goose Up

-- When the ad was posted. imot.bg puts it in the ad ID: characters 3-12 are a
-- unix timestamp ('1c179187898057407' → 1791878980 → 2026-10-13 08:09:40 UTC).
-- Known for every ad, unlike published_at, which needs the ad's own page and is
-- missing once an ad has been edited. NULL if an ID ever has another format.
ALTER TABLE listings ADD COLUMN posted_at timestamptz GENERATED ALWAYS AS (
    CASE WHEN id ~ '^[0-9][a-z][0-9]{15}$'
         THEN to_timestamp(substr(id, 3, 10)::double precision) END
) STORED;

CREATE INDEX listings_active_posted ON listings (posted_at DESC) WHERE status = 'active';

-- +goose Down
ALTER TABLE listings DROP COLUMN posted_at;
