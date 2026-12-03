-- +goose Up
CREATE TABLE models (
    name          TEXT PRIMARY KEY,
    file          TEXT NOT NULL,
    sha256        TEXT NOT NULL,
    size_bytes    BIGINT NOT NULL,
    min_ram_bytes BIGINT NOT NULL,
    context       INT NOT NULL
);

-- +goose Down
DROP TABLE models;
