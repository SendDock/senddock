-- +goose Up
ALTER TABLE api_keys
    ADD COLUMN scopes TEXT[] NOT NULL DEFAULT ARRAY['send', 'broadcast', 'subscribers:write', 'stats:read']::TEXT[];

-- +goose Down
ALTER TABLE api_keys
    DROP COLUMN scopes;
