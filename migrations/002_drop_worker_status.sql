-- +goose Up
-- Status is derived from last_seen_at by the registry (online/stale/offline/
-- pending). The stored column could only go stale, so it is removed.
ALTER TABLE workers DROP COLUMN status;

-- +goose Down
ALTER TABLE workers ADD COLUMN status TEXT NOT NULL DEFAULT 'pending';
