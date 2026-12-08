package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"node-agent/internal/coordinator/registry"
	"node-agent/migrations"
)

// Postgres implements Store with a pgx connection pool.
type Postgres struct {
	pool *pgxpool.Pool
}

var _ Store = (*Postgres)(nil)

// NewPostgres wraps an existing pool.
func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

// Pool returns the underlying pgx pool.
func (p *Postgres) Pool() *pgxpool.Pool {
	return p.pool
}

// Migrate applies the embedded Goose migrations. It is safe to call on every
// coordinator startup.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// SaveWorker inserts a worker or updates the durable fields if the id already
// exists. It is called on registration, not on every heartbeat.
func (p *Postgres) SaveWorker(ctx context.Context, worker registry.Worker) error {
	labels, err := marshalLabels(worker.Labels)
	if err != nil {
		return err
	}
	lastSeen := nullableTime(worker.LastSeen)

	_, err = p.pool.Exec(ctx, `
		INSERT INTO workers (
			id, hostname, os, arch, cpu_model, cpu_cores, ram_total_bytes,
			labels, secret_hash, last_seen_at, agent_version
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (id) DO UPDATE SET
			hostname = EXCLUDED.hostname,
			os = EXCLUDED.os,
			arch = EXCLUDED.arch,
			cpu_model = EXCLUDED.cpu_model,
			cpu_cores = EXCLUDED.cpu_cores,
			ram_total_bytes = EXCLUDED.ram_total_bytes,
			labels = EXCLUDED.labels,
			secret_hash = EXCLUDED.secret_hash,
			last_seen_at = EXCLUDED.last_seen_at,
			agent_version = EXCLUDED.agent_version`,
		worker.ID,
		worker.Hostname,
		worker.OS,
		worker.Arch,
		worker.CPUModel,
		worker.CPUCores,
		int64(worker.RAMTotalBytes),
		labels,
		worker.SecretHash[:],
		lastSeen,
		worker.Last.AgentVersion,
	)
	if err != nil {
		return fmt.Errorf("save worker %s: %w", worker.ID, err)
	}
	return nil
}

// LoadWorkers returns every persisted worker. LastSeen is loaded as-is, so the
// registry can keep the old timestamp until a fresh heartbeat arrives.
func (p *Postgres) LoadWorkers(ctx context.Context) ([]registry.Worker, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, hostname, os, arch,
		       COALESCE(cpu_model, ''), COALESCE(cpu_cores, 0),
		       ram_total_bytes, labels, secret_hash,
		       last_seen_at, COALESCE(agent_version, '')
		FROM workers
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("load workers: %w", err)
	}
	defer rows.Close()

	var workers []registry.Worker
	for rows.Next() {
		var (
			w           registry.Worker
			ramTotal    int64
			labelsJSON  []byte
			secretBytes []byte
			lastSeen    pgtype.Timestamptz
		)
		if err := rows.Scan(
			&w.ID, &w.Hostname, &w.OS, &w.Arch,
			&w.CPUModel, &w.CPUCores,
			&ramTotal, &labelsJSON, &secretBytes,
			&lastSeen, &w.Last.AgentVersion,
		); err != nil {
			return nil, fmt.Errorf("scan worker: %w", err)
		}
		if len(secretBytes) != len(w.SecretHash) {
			return nil, fmt.Errorf("worker %s: secret_hash has length %d, want %d", w.ID, len(secretBytes), len(w.SecretHash))
		}
		copy(w.SecretHash[:], secretBytes)
		w.RAMTotalBytes = uint64(ramTotal)
		w.Last.WorkerID = w.ID
		if lastSeen.Valid {
			w.LastSeen = lastSeen.Time
		}
		if err := json.Unmarshal(labelsJSON, &w.Labels); err != nil {
			return nil, fmt.Errorf("worker %s: decode labels: %w", w.ID, err)
		}
		workers = append(workers, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate workers: %w", err)
	}
	return workers, nil
}

// TouchLastSeen updates many workers in one statement. The caller batches
// heartbeats; this method must never be called once per heartbeat.
func (p *Postgres) TouchLastSeen(ctx context.Context, seen map[string]time.Time) error {
	if len(seen) == 0 {
		return nil
	}

	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	times := make([]time.Time, len(ids))
	for i, id := range ids {
		times[i] = seen[id]
	}

	_, err := p.pool.Exec(ctx, `
		UPDATE workers AS w
		SET last_seen_at = v.last_seen_at
		FROM (
			SELECT unnest($1::text[]) AS id,
			       unnest($2::timestamptz[]) AS last_seen_at
		) AS v
		WHERE w.id = v.id`, ids, times)
	if err != nil {
		return fmt.Errorf("touch last_seen: %w", err)
	}
	return nil
}

// CreateToken stores only the token hash plus expiry, use limit, and labels.
func (p *Postgres) CreateToken(ctx context.Context, hash []byte, expires time.Time, maxUses int, labels map[string]string) error {
	labelsJSON, err := marshalLabels(labels)
	if err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO join_tokens (token_hash, expires_at, max_uses, labels)
		VALUES ($1, $2, $3, $4)`, hash, expires, maxUses, labelsJSON)
	if err != nil {
		return fmt.Errorf("create join token: %w", err)
	}
	return nil
}

// ConsumeToken performs the check and increment in one UPDATE. If no row is
// returned, the token was unknown, expired, or exhausted.
func (p *Postgres) ConsumeToken(ctx context.Context, hash []byte) (map[string]string, error) {
	var labelsJSON []byte
	err := p.pool.QueryRow(ctx, `
		UPDATE join_tokens
		SET used_count = used_count + 1
		WHERE token_hash = $1
		  AND expires_at > now()
		  AND used_count < max_uses
		RETURNING labels`, hash).Scan(&labelsJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("consume join token: %w", err)
	}

	var labels map[string]string
	if err := json.Unmarshal(labelsJSON, &labels); err != nil {
		return nil, fmt.Errorf("decode join token labels: %w", err)
	}
	return labels, nil
}

// AddModel inserts or replaces model metadata by name.
func (p *Postgres) AddModel(ctx context.Context, m Model) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO models (name, file, sha256, size_bytes, min_ram_bytes, context)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (name) DO UPDATE SET
			file = EXCLUDED.file,
			sha256 = EXCLUDED.sha256,
			size_bytes = EXCLUDED.size_bytes,
			min_ram_bytes = EXCLUDED.min_ram_bytes,
			context = EXCLUDED.context`,
		m.Name, m.File, m.SHA256, m.SizeBytes, m.MinRAMBytes, m.Context)
	if err != nil {
		return fmt.Errorf("add model: %w", err)
	}
	return nil
}

// GetModel returns the model with the given name, or ErrModelNotFound.
func (p *Postgres) GetModel(ctx context.Context, name string) (Model, error) {
	var m Model
	err := p.pool.QueryRow(ctx, `
		SELECT name, file, sha256, size_bytes, min_ram_bytes, context
		FROM models WHERE name = $1`, name).
		Scan(&m.Name, &m.File, &m.SHA256, &m.SizeBytes, &m.MinRAMBytes, &m.Context)
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, ErrModelNotFound
	}
	if err != nil {
		return Model{}, fmt.Errorf("get model: %w", err)
	}
	return m, nil
}

// ListModels returns all models sorted by name, never nil.
func (p *Postgres) ListModels(ctx context.Context) ([]Model, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT name, file, sha256, size_bytes, min_ram_bytes, context
		FROM models ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	defer rows.Close()

	out := make([]Model, 0)
	for rows.Next() {
		var m Model
		if err := rows.Scan(&m.Name, &m.File, &m.SHA256, &m.SizeBytes, &m.MinRAMBytes, &m.Context); err != nil {
			return nil, fmt.Errorf("scan model: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	return out, nil
}

func marshalLabels(labels map[string]string) ([]byte, error) {
	if labels == nil {
		return []byte("{}"), nil
	}
	b, err := json.Marshal(labels)
	if err != nil {
		return nil, fmt.Errorf("encode labels: %w", err)
	}
	return b, nil
}

func nullableTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (p *Postgres) CreateTask(ctx context.Context, t Task) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO tasks (id,user_id,model,status,worker_id,created_at,started_at,finished_at,error,prompt_tokens,completion_tokens) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		t.ID, t.UserID, t.Model, t.Status, nilIfEmpty(t.WorkerID), t.CreatedAt, t.StartedAt, t.FinishedAt, nilIfEmptyStr(t.Error), t.PromptTokens, t.CompletionTokens)
	return err
}

func (p *Postgres) SetTaskStatus(ctx context.Context, id, from, to string) error {
	if !CanTransition(from, to) {
		return ErrTaskConflict
	}
	tag, err := p.pool.Exec(ctx, `UPDATE tasks SET status=$1 WHERE id=$2 AND status=$3`, to, id, from)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrTaskConflict
	}
	return nil
}

func (p *Postgres) SetTaskWorker(ctx context.Context, id, workerID string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE tasks SET worker_id=$1 WHERE id=$2 AND status='assigned'`, workerID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrTaskConflict
	}
	return nil
}

func (p *Postgres) SetTaskResult(ctx context.Context, id string, promptTokens, completionTokens int) error {
	tag, err := p.pool.Exec(ctx, `UPDATE tasks SET status='done', prompt_tokens=$1, completion_tokens=$2, finished_at=now() WHERE id=$3 AND status='running'`, promptTokens, completionTokens, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrTaskConflict
	}
	return nil
}

func (p *Postgres) FailTasksOfWorker(ctx context.Context, workerID, reason string) error {
	_, err := p.pool.Exec(ctx, `UPDATE tasks SET status='failed', error=$1, finished_at=now() WHERE worker_id=$2 AND status IN ('assigned','running')`, reason, workerID)
	return err
}

func (p *Postgres) FailRunningTasksOfWorker(ctx context.Context, workerID, reason string) error {
	_, err := p.pool.Exec(ctx, `UPDATE tasks SET status='failed', error=$1, finished_at=now() WHERE worker_id=$2 AND status='running'`, reason, workerID)
	return err
}

func (p *Postgres) ListRunning(ctx context.Context) ([]Task, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,user_id,model,status,worker_id,created_at,started_at,finished_at,error,prompt_tokens,completion_tokens FROM tasks WHERE status IN ('running','assigned')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		var uid *int64
		var wid, errStr *string
		var started, finished *time.Time
		if err := rows.Scan(&t.ID, &uid, &t.Model, &t.Status, &wid, &t.CreatedAt, &started, &finished, &errStr, &t.PromptTokens, &t.CompletionTokens); err != nil {
			return nil, err
		}
		t.UserID = uid
		if wid != nil {
			t.WorkerID = *wid
		}
		t.StartedAt = started
		t.FinishedAt = finished
		if errStr != nil {
			t.Error = *errStr
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) GetTask(ctx context.Context, id string) (Task, error) {
	var t Task
	var uid *int64
	var wid, errStr *string
	var started, finished *time.Time
	err := p.pool.QueryRow(ctx, `SELECT id,user_id,model,status,worker_id,created_at,started_at,finished_at,error,prompt_tokens,completion_tokens FROM tasks WHERE id = $1`, id).
		Scan(&t.ID, &uid, &t.Model, &t.Status, &wid, &t.CreatedAt, &started, &finished, &errStr, &t.PromptTokens, &t.CompletionTokens)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Task{}, ErrTaskNotFound
		}
		return Task{}, err
	}
	t.UserID = uid
	if wid != nil {
		t.WorkerID = *wid
	}
	t.StartedAt = started
	t.FinishedAt = finished
	if errStr != nil {
		t.Error = *errStr
	}
	return t, nil
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func nilIfEmptyStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
