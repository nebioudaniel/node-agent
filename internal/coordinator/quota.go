package coordinator

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"node-agent/internal/coordinator/store"
)

// Quota limits for a user. Zero means unlimited.
type Quota struct {
	UserID             int64
	DailyTokenLimit    int // 0 = unlimited
	MaxConcurrentTasks int // 0 = unlimited
	DailyTokensUsed    int
	ResetDate          time.Time // date at which daily_tokens_used resets
}

// QuotaStore is the durable storage behavior for user quotas.
type QuotaStore interface {
	// GetQuota returns the quota for a user, creating a default one if none exists.
	GetQuota(ctx context.Context, userID int64) (*Quota, error)
	// SetQuota updates the limits for a user (admin only).
	SetQuota(ctx context.Context, userID int64, dailyTokenLimit, maxConcurrentTasks int) error
	// RecordTokens adds tokens used by a completed task and resets the daily
	// counter if the date has rolled over. Returns the new total.
	RecordTokens(ctx context.Context, userID int64, promptTokens, completionTokens int) (int, error)
	// CountConcurrentTasks returns the number of tasks for the user that are
	// assigned or running.
	CountConcurrentTasks(ctx context.Context, userID int64) (int, error)
}

var ErrQuotaExceeded = errors.New("quota exceeded")

// MemoryQuotaStore is an in-memory QuotaStore for tests.
type MemoryQuotaStore struct {
	mu     sync.RWMutex
	quotas map[int64]*Quota
	now    func() time.Time
}

var _ QuotaStore = (*MemoryQuotaStore)(nil)

func NewMemoryQuotaStore() *MemoryQuotaStore {
	return &MemoryQuotaStore{
		quotas: make(map[int64]*Quota),
		now:    time.Now,
	}
}

func (m *MemoryQuotaStore) GetQuota(ctx context.Context, userID int64) (*Quota, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, ok := m.quotas[userID]
	if !ok {
		q = &Quota{UserID: userID}
		m.quotas[userID] = q
	}
	now := m.now()
	if now.Year() != q.ResetDate.Year() || now.YearDay() != q.ResetDate.YearDay() {
		q.DailyTokensUsed = 0
		q.ResetDate = now
	}
	cp := *q
	return &cp, nil
}

func (m *MemoryQuotaStore) SetQuota(ctx context.Context, userID int64, dailyTokenLimit, maxConcurrentTasks int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, ok := m.quotas[userID]
	if !ok {
		q = &Quota{UserID: userID}
		m.quotas[userID] = q
	}
	q.DailyTokenLimit = dailyTokenLimit
	q.MaxConcurrentTasks = maxConcurrentTasks
	return nil
}

func (m *MemoryQuotaStore) RecordTokens(ctx context.Context, userID int64, promptTokens, completionTokens int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, ok := m.quotas[userID]
	if !ok {
		q = &Quota{UserID: userID}
		m.quotas[userID] = q
	}
	now := m.now()
	if now.After(q.ResetDate) || now.YearDay() != q.ResetDate.YearDay() || now.Year() != q.ResetDate.Year() {
		q.DailyTokensUsed = 0
		q.ResetDate = now
	}
	q.DailyTokensUsed += promptTokens + completionTokens
	return q.DailyTokensUsed, nil
}

func (m *MemoryQuotaStore) CountConcurrentTasks(ctx context.Context, userID int64) (int, error) {
	// MemoryQuotaStore doesn't track tasks; this is a stub.
	// PostgresQuotaStore implements the real count via SQL join.
	return 0, nil
}

func (m *MemoryQuotaStore) SetNow(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// PostgresQuotaStore is the Postgres-backed QuotaStore.
type PostgresQuotaStore struct {
	pg       *store.Postgres
	tasks    store.TaskStore
	now      func() time.Time
}

var _ QuotaStore = (*PostgresQuotaStore)(nil)

func NewPostgresQuotaStore(pg *store.Postgres, tasks store.TaskStore) *PostgresQuotaStore {
	return &PostgresQuotaStore{
		pg:     pg,
		tasks:  tasks,
		now:    time.Now,
	}
}

func (p *PostgresQuotaStore) GetQuota(ctx context.Context, userID int64) (*Quota, error) {
	var q Quota
	var resetDate time.Time
	err := p.pg.Pool().QueryRow(ctx, `
		SELECT user_id, daily_token_limit, max_concurrent_tasks, daily_tokens_used, reset_date
		FROM user_quotas WHERE user_id = $1`, userID).
		Scan(&q.UserID, &q.DailyTokenLimit, &q.MaxConcurrentTasks, &q.DailyTokensUsed, &resetDate)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			_, err := p.pg.Pool().Exec(ctx, `
				INSERT INTO user_quotas (user_id, daily_token_limit, max_concurrent_tasks, daily_tokens_used, reset_date)
				VALUES ($1, 0, 0, 0, CURRENT_DATE)`, userID)
			if err != nil {
				return nil, err
			}
			return &Quota{UserID: userID}, nil
		}
		return nil, err
	}
	q.ResetDate = resetDate
	return &q, nil
}

func (p *PostgresQuotaStore) SetQuota(ctx context.Context, userID int64, dailyTokenLimit, maxConcurrentTasks int) error {
	_, err := p.pg.Pool().Exec(ctx, `
		INSERT INTO user_quotas (user_id, daily_token_limit, max_concurrent_tasks, daily_tokens_used, reset_date)
		VALUES ($1, $2, $3, 0, CURRENT_DATE)
		ON CONFLICT (user_id) DO UPDATE SET
			daily_token_limit = EXCLUDED.daily_token_limit,
			max_concurrent_tasks = EXCLUDED.max_concurrent_tasks`,
		userID, dailyTokenLimit, maxConcurrentTasks)
	return err
}

func (p *PostgresQuotaStore) RecordTokens(ctx context.Context, userID int64, promptTokens, completionTokens int) (int, error) {
	now := p.now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	_, err := p.pg.Pool().Exec(ctx, `
		UPDATE user_quotas
		SET daily_tokens_used = 0, reset_date = $1
		WHERE user_id = $2 AND reset_date < $1`, today, userID)
	if err != nil {
		return 0, err
	}

	var total int
	err = p.pg.Pool().QueryRow(ctx, `
		UPDATE user_quotas
		SET daily_tokens_used = daily_tokens_used + $1 + $2
		WHERE user_id = $3
		RETURNING daily_tokens_used`, promptTokens, completionTokens, userID).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total, nil
}

func (p *PostgresQuotaStore) CountConcurrentTasks(ctx context.Context, userID int64) (int, error) {
	var n int
	err := p.pg.Pool().QueryRow(ctx, `
		SELECT COUNT(*) FROM tasks
		WHERE user_id = $1 AND status IN ('assigned', 'running')`, userID).Scan(&n)
	return n, err
}
