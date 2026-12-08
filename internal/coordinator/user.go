package coordinator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"node-agent/internal/coordinator/store"
)

// Role values.
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// ValidRole reports whether role is one of the allowed values.
func ValidRole(role string) bool {
	switch role {
	case RoleAdmin, RoleUser:
		return true
	}
	return false
}

// User is a registered platform user. Only the bcrypt hash is stored; the
// plaintext password is never written to disk or logs.
type User struct {
	ID           int64
	Email        string
	PasswordHash string
	Role         string
	Disabled     bool
	CreatedAt    time.Time
}

// HashPassword returns the bcrypt hash of password. An error is returned only
// if bcrypt itself fails.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// CheckPassword reports whether candidate matches the stored bcrypt hash.
func CheckPassword(storedHash, candidate string) bool {
	return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(candidate)) == nil
}

// UserStore is the durable storage behavior for users. Implementations must be
// concurrency-safe.
type UserStore interface {
	CreateUser(ctx context.Context, email, passwordHash, role string) (*User, error)
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUser(ctx context.Context, id int64) (*User, error)
	ListUsers(ctx context.Context) ([]*User, error)
	SetUserDisabled(ctx context.Context, id int64, disabled bool) error
	SetUserRole(ctx context.Context, id int64, role string) error
	CountUsers(ctx context.Context) (int, error)
}

var (
	ErrUserNotFound      = errors.New("user not found")
	ErrUserExists        = errors.New("user already exists")
	ErrInvalidRole       = errors.New("invalid role")
	ErrCannotDisableSelf = errors.New("cannot disable your own account")
)

// MemoryUserStore is an in-memory UserStore implementation for tests.
type MemoryUserStore struct {
	mu     sync.RWMutex
	users  map[int64]*User
	byEmail map[string]int64
	nextID int64
	now    func() time.Time
}

var _ UserStore = (*MemoryUserStore)(nil)

func NewMemoryUserStore() *MemoryUserStore {
	return &MemoryUserStore{
		users:   make(map[int64]*User),
		byEmail: make(map[string]int64),
		now:     time.Now,
	}
}

func (m *MemoryUserStore) CreateUser(ctx context.Context, email, passwordHash, role string) (*User, error) {
	if !ValidRole(role) {
		return nil, ErrInvalidRole
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byEmail[email]; ok {
		return nil, ErrUserExists
	}
	m.nextID++
	u := &User{
		ID:           m.nextID,
		Email:        email,
		PasswordHash: passwordHash,
		Role:         role,
		CreatedAt:    m.now(),
	}
	m.users[u.ID] = u
	m.byEmail[email] = u.ID
	return u, nil
}

func (m *MemoryUserStore) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.byEmail[email]
	if !ok {
		return nil, ErrUserNotFound
	}
	return m.users[id], nil
}

func (m *MemoryUserStore) GetUser(ctx context.Context, id int64) (*User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	return u, nil
}

func (m *MemoryUserStore) ListUsers(ctx context.Context) ([]*User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*User, 0, len(m.users))
	for _, u := range m.users {
		cp := *u
		out = append(out, &cp)
	}
	return out, nil
}

func (m *MemoryUserStore) SetUserDisabled(ctx context.Context, id int64, disabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return ErrUserNotFound
	}
	u.Disabled = disabled
	return nil
}

func (m *MemoryUserStore) SetUserRole(ctx context.Context, id int64, role string) error {
	if !ValidRole(role) {
		return ErrInvalidRole
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return ErrUserNotFound
	}
	u.Role = role
	return nil
}

func (m *MemoryUserStore) CountUsers(ctx context.Context) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.users), nil
}

// PostgresUserStore is the Postgres-backed UserStore.
type PostgresUserStore struct {
	pg *store.Postgres
}

var _ UserStore = (*PostgresUserStore)(nil)

func NewPostgresUserStore(pg *store.Postgres) *PostgresUserStore {
	return &PostgresUserStore{pg: pg}
}

func (p *PostgresUserStore) CreateUser(ctx context.Context, email, passwordHash, role string) (*User, error) {
	if !ValidRole(role) {
		return nil, ErrInvalidRole
	}
	var id int64
	err := p.pg.Pool().QueryRow(ctx, `
		INSERT INTO users (email, password_hash, role)
		VALUES ($1, $2, $3)
		RETURNING id`, email, passwordHash, role).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return p.GetUser(ctx, id)
}

func (p *PostgresUserStore) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	var u User
	var disabled bool
	var createdAt time.Time
	err := p.pg.Pool().QueryRow(ctx, `
		SELECT id, email, password_hash, role, disabled, created_at
		FROM users WHERE email = $1`, email).
		Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &disabled, &createdAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	u.Disabled = disabled
	u.CreatedAt = createdAt
	return &u, nil
}

func (p *PostgresUserStore) GetUser(ctx context.Context, id int64) (*User, error) {
	var u User
	var disabled bool
	var createdAt time.Time
	err := p.pg.Pool().QueryRow(ctx, `
		SELECT id, email, password_hash, role, disabled, created_at
		FROM users WHERE id = $1`, id).
		Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &disabled, &createdAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	u.Disabled = disabled
	u.CreatedAt = createdAt
	return &u, nil
}

func (p *PostgresUserStore) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := p.pg.Pool().Query(ctx, `
		SELECT id, email, password_hash, role, disabled, created_at
		FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*User, 0)
	for rows.Next() {
		var u User
		var disabled bool
		var createdAt time.Time
		if err := rows.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &disabled, &createdAt); err != nil {
			return nil, err
		}
		u.Disabled = disabled
		u.CreatedAt = createdAt
		out = append(out, &u)
	}
	return out, rows.Err()
}

func (p *PostgresUserStore) SetUserDisabled(ctx context.Context, id int64, disabled bool) error {
	tag, err := p.pg.Pool().Exec(ctx, `UPDATE users SET disabled=$1 WHERE id=$2`, disabled, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrUserNotFound
	}
	return nil
}

func (p *PostgresUserStore) SetUserRole(ctx context.Context, id int64, role string) error {
	if !ValidRole(role) {
		return ErrInvalidRole
	}
	tag, err := p.pg.Pool().Exec(ctx, `UPDATE users SET role=$1 WHERE id=$2`, role, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrUserNotFound
	}
	return nil
}

func (p *PostgresUserStore) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := p.pg.Pool().QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}
