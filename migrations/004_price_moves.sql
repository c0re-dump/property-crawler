-- +goose Up

-- imot.bg shows each ad's past prices. They are read once for ads it marks as
-- moved up or down (trend), and again whenever the price or the marker changes.
ALTER TABLE listings
    ADD COLUMN history_read_at  timestamptz,                  -- NULL = needs reading, if trend is set
    ADD COLUMN history_attempts smallint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE listings DROP COLUMN history_read_at, DROP COLUMN history_attempts;
