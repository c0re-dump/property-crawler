-- +goose Up

-- Street as given in imot.bg's own street field ('бул. Витоша'); NULL if the ad
-- doesn't give one (most don't). Set by sweeps and by the enricher.
ALTER TABLE listings ADD COLUMN street text;

-- Ads whose page has been read already have it in details; spell the prefix as
-- imot.CleanStreet does ('Ул.Бачо Киро' → 'ул. Бачо Киро').
UPDATE listings SET street = regexp_replace(regexp_replace(regexp_replace(details->>'street',
        '^[Уу][Лл]\.\s*', 'ул. '), '^[Бб][Уу][Лл]\.\s*', 'бул. '), '^[Пп][Лл]\.\s*', 'пл. ')
WHERE details->>'street' <> '';

-- +goose Down
ALTER TABLE listings DROP COLUMN street;
