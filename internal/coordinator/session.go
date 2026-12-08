package coordinator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"node-agent/internal/coordinator/store"
)

// Session is a server-side session bound to one user.
type Session struct {
	ID        string
	UserID    int64
	ExpiresAt time.Time
}

// SessionStore is the durable storage behavior for sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, userID int64, expiresAt time.Time) (sessionID string, err error)
	GetSession(ctx context.Context, sessionID string) (*Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
	DeleteSessionsForUser(ctx context.Context, userID int64) error
}

var ErrSessionNotFound = errors.New("session not found")

// MemorySessionStore is an in-memory SessionStore for tests.
type MemorySessionStore struct {
	mu       sync.RWMutex
	sessions map[string]*Session
	byUser   map[int64]map[string]struct{}
	now      func() time.Time
}

var _ SessionStore = (*MemorySessionStore)(nil)

func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{
		sessions: make(map[string]*Session),
		byUser:   make(map[int64]map[string]struct{}),
		now:      time.Now,
	}
}

func (s *MemorySessionStore) CreateSession(ctx context.Context, userID int64, expiresAt time.Time) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw)
	sess := &Session{ID: id, UserID: userID, ExpiresAt: expiresAt}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = sess
	if s.byUser[userID] == nil {
		s.byUser[userID] = make(map[string]struct{})
	}
	s.byUser[userID][id] = struct{}{}
	return id, nil
}

func (s *MemorySessionStore) GetSession(ctx context.Context, sessionID string) (*Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, ErrSessionNotFound
	}
	if !s.now().Before(sess.ExpiresAt) {
		return nil, ErrSessionNotFound
	}
	return sess, nil
}

func (s *MemorySessionStore) DeleteSession(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil
	}
	delete(s.sessions, sessionID)
	if users, ok := s.byUser[sess.UserID]; ok {
		delete(users, sessionID)
	}
	return nil
}

func (s *MemorySessionStore) DeleteSessionsForUser(ctx context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, ok := s.byUser[userID]
	if !ok {
		return nil
	}
	for id := range ids {
		delete(s.sessions, id)
	}
	delete(s.byUser, userID)
	return nil
}

// PostgresSessionStore is the Postgres-backed SessionStore.
type PostgresSessionStore struct {
	pg *store.Postgres
}

var _ SessionStore = (*PostgresSessionStore)(nil)

func NewPostgresSessionStore(pg *store.Postgres) *PostgresSessionStore {
	return &PostgresSessionStore{pg: pg}
}

func (p *PostgresSessionStore) CreateSession(ctx context.Context, userID int64, expiresAt time.Time) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw)
	_, err := p.pg.Pool().Exec(ctx, `
		INSERT INTO sessions (id, user_id, expires_at)
		VALUES ($1, $2, $3)`, id, userID, expiresAt)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (p *PostgresSessionStore) GetSession(ctx context.Context, sessionID string) (*Session, error) {
	var sess Session
	var userID int64
	var expiresAt time.Time
	err := p.pg.Pool().QueryRow(ctx, `
		SELECT id, user_id, expires_at
		FROM sessions WHERE id = $1`, sessionID).
		Scan(&sess.ID, &userID, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	if !time.Now().Before(expiresAt) {
		return nil, ErrSessionNotFound
	}
	sess.UserID = userID
	sess.ExpiresAt = expiresAt
	return &sess, nil
}

func (p *PostgresSessionStore) DeleteSession(ctx context.Context, sessionID string) error {
	_, err := p.pg.Pool().Exec(ctx, `DELETE FROM sessions WHERE id = $1`, sessionID)
	return err
}

func (p *PostgresSessionStore) DeleteSessionsForUser(ctx context.Context, userID int64) error {
	_, err := p.pg.Pool().Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	return err
}
