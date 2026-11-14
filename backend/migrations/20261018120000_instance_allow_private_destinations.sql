-- +goose Up
ALTER TABLE instance_settings
    ADD COLUMN allow_private_destinations BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE instance_settings
    DROP COLUMN allow_private_destinations;
