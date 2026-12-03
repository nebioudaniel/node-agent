-- +goose Up
CREATE TABLE tasks (
    id TEXT PRIMARY KEY,
    user_id BIGINT,
    model TEXT NOT NULL,
    status TEXT NOT NULL,
    worker_id TEXT REFERENCES workers(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    error TEXT,
    prompt_tokens INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE tasks;
" filePath">
/Users/admin/Desktop/node-agent/migrations/004_tasks.sql