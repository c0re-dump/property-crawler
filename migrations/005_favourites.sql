-- +goose Up

-- Set from the web page; the crawler never touches it.
ALTER TABLE listings ADD COLUMN favourited_at timestamptz; -- NULL = not a favourite

-- +goose Down
ALTER TABLE listings DROP COLUMN favourited_at;
