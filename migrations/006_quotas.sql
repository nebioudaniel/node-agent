-- +goose Up
CREATE TABLE user_quotas (
    user_id            BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    daily_token_limit  INT NOT NULL DEFAULT 0,
    max_concurrent_tasks INT NOT NULL DEFAULT 0,
    daily_tokens_used  INT NOT NULL DEFAULT 0,
    reset_date         DATE NOT NULL DEFAULT CURRENT_DATE
);

-- +goose Down
DROP TABLE IF EXISTS user_quotas;
