-- +goose Up
ALTER TABLE notes ADD COLUMN tag VARCHAR(64) NOT NULL DEFAULT '' AFTER body;

-- +goose Down
ALTER TABLE notes DROP COLUMN tag;
