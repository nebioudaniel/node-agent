-- +goose Up
CREATE TABLE workers (
    id              TEXT PRIMARY KEY,
    hostname        TEXT NOT NULL,
    os              TEXT NOT NULL,
    arch            TEXT NOT NULL,
    cpu_model       TEXT,
    cpu_cores       INT,
    ram_total_bytes BIGINT NOT NULL,
    labels          JSONB NOT NULL DEFAULT '{}',
    secret_hash     BYTEA NOT NULL,
    status          TEXT NOT NULL DEFAULT 'pending',
    last_seen_at    TIMESTAMPTZ,
    agent_version   TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE join_tokens (
    id          BIGSERIAL PRIMARY KEY,
    token_hash  BYTEA NOT NULL UNIQUE,
    expires_at  TIMESTAMPTZ NOT NULL,
    max_uses    INT NOT NULL DEFAULT 1,
    used_count  INT NOT NULL DEFAULT 0,
    labels      JSONB NOT NULL DEFAULT '{}'
);

-- +goose Down
DROP TABLE join_tokens;
DROP TABLE workers;
