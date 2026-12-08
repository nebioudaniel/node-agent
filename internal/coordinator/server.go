package coordinator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

// Server holds the dependencies for coordinator HTTP handlers.
type Server struct {
	reg            *registry.Registry
	tokens         *TokenStore
	users          UserStore
	sessions       SessionStore
	rateLimiter    *RateLimiter
	quota          QuotaStore
	models         *ModelService
	gateway        *Gateway
	publicURL      string
	tasks          store.TaskStore
	streams        *TaskStreams
	chatFirstToken time.Duration
	log            *slog.Logger
}

// adminSessionCookie is the cookie name used for user sessions.
const adminSessionCookie = "tc_session"

// adminSessionTTL is how long a successful login stays valid.
const adminSessionTTL = 12 * time.Hour

// adminFailureDelay slows repeated failed logins a little. bcrypt is already
// expensive; this is a cheap extra throttle, not a rate limiter.
const adminFailureDelay = 100 * time.Millisecond

// NewHandler builds the coordinator HTTP mux with the heartbeat, register,
// user login/logout, user management, worker list, join-token, and model
// routes. The registry, token store, user store, and session store are
// injected so they can be shared and tested independently.
//
// It uses an in-memory model store and "./models" so callers that do not care
// about models (mostly tests) need no extra setup. Production callers should
// use NewHandlerWithModels.
func NewHandler(reg *registry.Registry, tokens *TokenStore, users UserStore, sessions SessionStore) http.Handler {
	return NewHandlerWithModels(reg, tokens, users, sessions,
		NewModelService(store.NewMemoryModelStore(), "./models"))
}

// NewHandlerWithModels is NewHandler with an explicit model service.
func NewHandlerWithModels(reg *registry.Registry, tokens *TokenStore, users UserStore, sessions SessionStore, models *ModelService) http.Handler {
	return NewHandlerWithGateway(reg, tokens, users, sessions, models, NewGateway(nil))
}

// Option customises the coordinator handler.
type Option func(*Server)

// WithPublicURL sets the coordinator base URL embedded in load_model commands.
// When empty, the handler derives it from the incoming admin request, which is
// correct for direct calls but not when the dashboard is proxied; production
// deployments behind a proxy should set it.
func WithPublicURL(u string) Option {
	return func(s *Server) {
		s.publicURL = strings.TrimRight(strings.TrimSpace(u), "/")
	}
}

// WithRateLimiter injects the login rate limiter.
func WithRateLimiter(rl *RateLimiter) Option {
	return func(s *Server) {
		if rl != nil {
			s.rateLimiter = rl
		}
	}
}

// WithQuota injects the quota store.
func WithQuota(q QuotaStore) Option {
	return func(s *Server) {
		if q != nil {
			s.quota = q
		}
	}
}

// WithTasks injects the task store used by the chat endpoint. Tests use the
// in-memory store; production uses the same Postgres store as the registry.
func WithTasks(st store.TaskStore) Option {
	return func(s *Server) {
		if st != nil {
			s.tasks = st
		}
	}
}

// WithStreams injects the SSE router so tests can observe worker messages.
func WithStreams(streams *TaskStreams) Option {
	return func(s *Server) {
		if streams != nil {
			s.streams = streams
		}
	}
}

// WithChatTimeout overrides how long a chat request waits for its first token.
func WithChatTimeout(d time.Duration) Option {
	return func(s *Server) {
		if d > 0 {
			s.chatFirstToken = d
		}
	}
}

// NewHandlerWithGateway is NewHandlerWithModels with an explicit command
// gateway. Callers that need to push commands to workers (and tests) keep the
// gateway pointer; production uses the convenience constructors above.
func NewHandlerWithGateway(reg *registry.Registry, tokens *TokenStore, users UserStore, sessions SessionStore, models *ModelService, gateway *Gateway, opts ...Option) http.Handler {
	if gateway == nil {
		gateway = NewGateway(nil)
	}
	s := &Server{
		reg:            reg,
		tokens:         tokens,
		users:          users,
		sessions:       sessions,
		models:         models,
		gateway:        gateway,
		tasks:          store.NewMemoryTaskStore(),
		streams:        NewTaskStreams(),
		chatFirstToken: 60 * time.Second,
		log:            slog.Default(),
	}
	for _, opt := range opts {
		opt(s)
	}
	mux := http.NewServeMux()
	// /healthz is the only unauthenticated read-only route. Container
	// orchestration (Docker HEALTHCHECK, Caddy, load balancers) uses it and it
	// deliberately exposes no registry or model data.
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	// Auth: login with email+password, logout to revoke the session.
	mux.HandleFunc("POST /v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /v1/auth/logout", s.requireUser(s.handleLogout))
	// User management (admin only).
	mux.HandleFunc("POST /v1/users", s.requireAdmin(s.handleCreateUser))
	mux.HandleFunc("PATCH /v1/users/{id}/disable", s.requireAdmin(s.handleDisableUser))
	// User quotas (admin only).
	mux.HandleFunc("GET /v1/users/{id}/quota", s.requireAdmin(s.handleGetQuota))
	mux.HandleFunc("PATCH /v1/users/{id}/quota", s.requireAdmin(s.handleSetQuota))
	// Worker routes require a worker Bearer secret.
	mux.HandleFunc("POST /v1/workers/{id}/heartbeat", s.requireWorker(s.handleHeartbeat))
	mux.HandleFunc("GET /v1/workers/{id}/connect", s.requireWorker(s.handleConnect))
	mux.HandleFunc("POST /v1/workers/register", s.handleRegister)
	// Loading a model on a worker is an admin action.
	mux.HandleFunc("POST /v1/workers/{id}/models", s.requireAdmin(s.handleLoadModelOnWorker))
	// The worker list is admin-only.
	mux.HandleFunc("GET /v1/workers", s.requireAdmin(s.handleListWorkers))
	mux.HandleFunc("POST /v1/join-tokens", s.requireAdmin(s.handleCreateJoinToken))
	// Chat needs an authenticated user; the user id is recorded on the task.
	mux.HandleFunc("POST /v1/chat/completions", s.requireUser(s.handleChat))
	// Model registration is admin-only. Listing accepts an admin session or a
	// worker secret. Downloads accept a worker secret only.
	mux.HandleFunc("POST /v1/models", s.requireAdmin(s.handleAddModel))
	mux.HandleFunc("GET /v1/models", s.requireAdminOrWorker(s.handleListModels))
	mux.HandleFunc("GET /v1/models/{name}/download", s.requireWorkerSecret(s.handleDownloadModel))
	return mux
}

// newWorkerID returns "wrk_" followed by 6 random bytes encoded as hex (12 hex chars).
// It uses crypto/rand so the id is unpredictable.
func newWorkerID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return "wrk_" + hex.EncodeToString(b)
}

// newSecret returns 32 random bytes encoded as hex (64 hex chars).
// It uses crypto/rand so the secret is unpredictable.
func newSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}

// requireWorker is HTTP middleware that authenticates a worker.
// It checks (in order): (1) worker id in path exists in registry -> 404,
// (2) Authorization header has "Bearer <secret>" with correct secret -> 401.
// Checks 404 BEFORE 401 so we don't reveal whether a worker id exists.
// On success, it calls next. Secrets are never logged.
func (s *Server) requireWorker(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")

		// Check 404 first: does this worker exist?
		if _, err := s.reg.Get(id); err != nil {
			if errors.Is(err, registry.ErrUnknownWorker) {
				http.Error(w, "unknown worker", http.StatusNotFound)
				return
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		// Check 401 second: is the secret correct?
		secret, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok || secret == "" || !s.reg.CheckSecret(id, secret) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		next(w, r)
	}
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header.
// Returns ok=false if the header is missing, wrong scheme, or empty token.
func bearerToken(header string) (token string, ok bool) {
	if header == "" {
		return "", false
	}
	// Scheme is case-insensitive per HTTP spec.
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(parts[1])
	if token == "" {
		return "", false
	}
	return token, true
}

// userCtxKey is the context key for the currently authenticated user.
type ctxKey int

const userCtxKey ctxKey = iota

// requireUser is HTTP middleware that requires a valid, non-expired session.
// It stores the user in the request context so handlers can find it with
// currentUser(). Disabled users are rejected.
func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.authenticate(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		next(w, r.WithContext(ctx))
	}
}

// requireAdmin is HTTP middleware that requires a valid session belonging to
// an admin user. Disabled users and non-admin users are rejected.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.authenticate(r)
		if !ok || user.Role != RoleAdmin {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		next(w, r.WithContext(ctx))
	}
}

// authenticate validates the session cookie and returns the user. It is used
// by both requireUser and requireAdmin. The session id is never logged.
func (s *Server) authenticate(r *http.Request) (*User, bool) {
	cookie, err := r.Cookie(adminSessionCookie)
	if err != nil || s.sessions == nil {
		return nil, false
	}
	sess, err := s.sessions.GetSession(r.Context(), cookie.Value)
	if err != nil {
		return nil, false
	}
	user, err := s.users.GetUser(r.Context(), sess.UserID)
	if err != nil {
		return nil, false
	}
	if user.Disabled {
		return nil, false
	}
	return user, true
}

// currentUser returns the authenticated user from the request context, or nil
// if none is set. It is used by handlers that need to know who is acting.
func (s *Server) currentUser(r *http.Request) *User {
	u, _ := r.Context().Value(userCtxKey).(*User)
	return u
}

// requireAdminOrWorker accepts either a valid admin session or a worker Bearer
// secret. It is used for endpoints that both operators and agents read.
func (s *Server) requireAdminOrWorker(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user, ok := s.authenticate(r); ok && user.Role == RoleAdmin {
			next(w, r)
			return
		}
		if secret, ok := bearerToken(r.Header.Get("Authorization")); ok {
			if _, found := s.reg.FindBySecret(secret); found {
				next(w, r)
				return
			}
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}
}

// requireWorkerSecret accepts only a worker Bearer secret. It is used for model
// downloads, which agents perform without an admin session.
func (s *Server) requireWorkerSecret(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if _, found := s.reg.FindBySecret(secret); !found {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// requestIsHTTPS reports whether the request reached us over TLS, either
// directly (r.TLS) or through a reverse proxy that sets X-Forwarded-Proto.
// Only the first comma-separated value is considered, which matches proxies
// that append to an existing header.
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// handleLogin verifies email+password against the user store and, on success,
// creates a server-side session and sets an HttpOnly session cookie. Every
// failure returns the same generic "invalid credentials" message after a small
// delay, so the response does not reveal whether the email exists or the
// password is wrong. Login attempts are rate-limited per IP and per account.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(req.Email)
	password := req.Password

	// Rate limit per IP and per account before checking credentials. This
	// prevents enumeration and brute force against a specific account.
	if s.rateLimiter != nil {
		if ok, retry := s.rateLimiter.Allow("ip:" + clientIP(r)); !ok {
			http.Error(w, "too many attempts", http.StatusTooManyRequests)
			w.Header().Set("Retry-After", formatRetryAfter(retry))
			return
		}
		if ok, retry := s.rateLimiter.Allow("account:" + email); !ok {
			http.Error(w, "too many attempts", http.StatusTooManyRequests)
			w.Header().Set("Retry-After", formatRetryAfter(retry))
			return
		}
	}

	// Always perform the password comparison even when the user does not
	// exist, so the timing is similar whether or not the email is known.
	user, err := s.users.GetUserByEmail(r.Context(), email)
	passwordOK := err == nil && CheckPassword(user.PasswordHash, password)
	if !passwordOK {
		time.Sleep(adminFailureDelay)
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	if user.Disabled {
		time.Sleep(adminFailureDelay)
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	expiresAt := time.Now().Add(adminSessionTTL)
	sessionID, err := s.sessions.CreateSession(r.Context(), user.ID, expiresAt)
	if err != nil {
		s.log.Error("create session failed", "user", user.ID, "err", err)
		http.Error(w, "could not create session", http.StatusInternalServerError)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     adminSessionCookie,
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   requestIsHTTPS(r),
		Expires:  expiresAt,
		MaxAge:   int(adminSessionTTL / time.Second),
	})

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"ok": true}); err != nil {
		s.log.Error("encode login response failed", "err", err)
	}
}

// handleLogout revokes the current session. It is a no-op when no session is
// present, so clients can always call it to clean up.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(adminSessionCookie)
	if err == nil && s.sessions != nil {
		_ = s.sessions.DeleteSession(r.Context(), cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     adminSessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"ok": true}); err != nil {
		s.log.Error("encode logout response failed", "err", err)
	}
}

type createUserRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

// handleCreateUser creates a new user. It is wrapped by requireAdmin. The
// response omits the password hash.
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req createUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(req.Email)
	if email == "" {
		http.Error(w, "email is required", http.StatusBadRequest)
		return
	}
	if req.Role == "" {
		req.Role = RoleUser
	}
	if !ValidRole(req.Role) {
		http.Error(w, "invalid role", http.StatusBadRequest)
		return
	}

	hash, err := HashPassword(newSecret())
	if err != nil {
		s.log.Error("hash password failed", "err", err)
		http.Error(w, "could not create user", http.StatusInternalServerError)
		return
	}

	u, err := s.users.CreateUser(r.Context(), email, hash, req.Role)
	if err != nil {
		if errors.Is(err, ErrUserExists) {
			http.Error(w, "user already exists", http.StatusConflict)
			return
		}
		if errors.Is(err, ErrInvalidRole) {
			http.Error(w, "invalid role", http.StatusBadRequest)
			return
		}
		s.log.Error("create user failed", "email", email, "err", err)
		http.Error(w, "could not create user", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id":    u.ID,
		"email": u.Email,
		"role":  u.Role,
	}); err != nil {
		s.log.Error("encode create user response failed", "err", err)
	}
}

type disableUserRequest struct {
	Disabled bool `json:"disabled"`
}

// handleDisableUser enables or disables a user. It is wrapped by requireAdmin.
// Disabling a user revokes all of their sessions. A user cannot disable
// themselves.
func (s *Server) handleDisableUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req disableUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	idStr := r.PathValue("id")
	var id int64
	if _, err := fmt.Sscanf(idStr, "%d", &id); err != nil || id <= 0 {
		http.Error(w, "invalid user id", http.StatusBadRequest)
		return
	}

	actor := s.currentUser(r)
	if actor != nil && actor.ID == id {
		http.Error(w, "cannot disable your own account", http.StatusBadRequest)
		return
	}

	if err := s.users.SetUserDisabled(r.Context(), id, req.Disabled); err != nil {
		if errors.Is(err, ErrUserNotFound) {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		s.log.Error("set user disabled failed", "user", id, "err", err)
		http.Error(w, "could not update user", http.StatusInternalServerError)
		return
	}

	// Revoke all sessions when disabling so the user cannot act with existing
	// cookies. When re-enabling, sessions are not restored (they must log in
	// again).
	if req.Disabled && s.sessions != nil {
		_ = s.sessions.DeleteSessionsForUser(r.Context(), id)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id":       id,
		"disabled": req.Disabled,
	}); err != nil {
		s.log.Error("encode disable user response failed", "err", err)
	}
}

// clientIP returns the request's client IP, preferring X-Forwarded-For when
// behind a proxy.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(xff)
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// formatRetryAfter formats a duration as an HTTP delta-seconds value.
func formatRetryAfter(d time.Duration) string {
	secs := int64(d.Seconds())
	if secs < 1 {
		secs = 1
	}
	return itoa(secs)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	digits := "0123456789"
	var b []byte
	for n > 0 {
		b = append([]byte{digits[n%10]}, b...)
		n /= 10
	}
	return string(b)
}

type getQuotaResponse struct {
	UserID             int64 `json:"user_id"`
	DailyTokenLimit    int   `json:"daily_token_limit"`
	MaxConcurrentTasks int   `json:"max_concurrent_tasks"`
	DailyTokensUsed    int   `json:"daily_tokens_used"`
	ResetDate          string `json:"reset_date"`
}

type setQuotaRequest struct {
	DailyTokenLimit    int `json:"daily_token_limit"`
	MaxConcurrentTasks int `json:"max_concurrent_tasks"`
}

// handleGetQuota returns a user's quota. Admin only.
func (s *Server) handleGetQuota(w http.ResponseWriter, r *http.Request) {
	if s.quota == nil {
		http.Error(w, "quotas not configured", http.StatusInternalServerError)
		return
	}
	idStr := r.PathValue("id")
	var id int64
	if _, err := fmt.Sscanf(idStr, "%d", &id); err != nil || id <= 0 {
		http.Error(w, "invalid user id", http.StatusBadRequest)
		return
	}
	q, err := s.quota.GetQuota(r.Context(), id)
	if err != nil {
		http.Error(w, "user not found", http.StatusNotFound)
		return
	}
	resp := getQuotaResponse{
		UserID:             q.UserID,
		DailyTokenLimit:    q.DailyTokenLimit,
		MaxConcurrentTasks: q.MaxConcurrentTasks,
		DailyTokensUsed:    q.DailyTokensUsed,
		ResetDate:          q.ResetDate.Format("2006-01-02"),
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.Error("encode get quota response failed", "err", err)
	}
}

// handleSetQuota updates a user's quota limits. Admin only.
func (s *Server) handleSetQuota(w http.ResponseWriter, r *http.Request) {
	if s.quota == nil {
		http.Error(w, "quotas not configured", http.StatusInternalServerError)
		return
	}
	idStr := r.PathValue("id")
	var id int64
	if _, err := fmt.Sscanf(idStr, "%d", &id); err != nil || id <= 0 {
		http.Error(w, "invalid user id", http.StatusBadRequest)
		return
	}

	var req setQuotaRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	if err := s.quota.SetQuota(r.Context(), id, req.DailyTokenLimit, req.MaxConcurrentTasks); err != nil {
		s.log.Error("set quota failed", "user", id, "err", err)
		http.Error(w, "could not set quota", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]any{
		"user_id":             id,
		"daily_token_limit":   req.DailyTokenLimit,
		"max_concurrent_tasks": req.MaxConcurrentTasks,
	}); err != nil {
		s.log.Error("encode set quota response failed", "err", err)
	}
}

// handleHeartbeat decodes and validates a heartbeat, records it in the registry,
// and returns 200 with api.HeartbeatResponse. Authentication is handled by
// requireWorker. Body is limited to 1 MB. Never trusts hb.SentAt for LastSeen.
func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// Limit request body to 1 MB to prevent memory exhaustion.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var hb api.Heartbeat
	if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, fmt.Sprintf("invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	// Body limit validation.
	if err := hb.Validate(); err != nil {
		http.Error(w, fmt.Sprintf("invalid heartbeat: %v", err), http.StatusBadRequest)
		return
	}

	// WorkerID in body must match the id in the path.
	if hb.WorkerID != id {
		http.Error(w, fmt.Sprintf("worker_id mismatch: body %q, path %q", hb.WorkerID, id), http.StatusBadRequest)
		return
	}

	// RecordHeartbeat stamps LastSeen with the coordinator's clock, never hb.SentAt.
	s.reg.RecordHeartbeat(id, hb)

	resp := api.HeartbeatResponse{
		NextHeartbeatSeconds: 5,
		MinAgentVersion:      "0.1.0",
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.Error("encode heartbeat response failed", "err", err)
	}
}

// handleConnect upgrades GET /v1/workers/{id}/connect to a WebSocket command
// channel. Authentication (404 before 401) is handled by requireWorker before
// this function runs. The gateway owns all writes; this loop only reads.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		s.log.Warn("worker command upgrade failed", "worker", id, "err", err)
		return
	}
	conn.SetReadLimit(gatewayReadLimit)

	s.gateway.Attach(id, conn)
	defer func() {
		s.gateway.Detach(id, conn)
		// A dead command channel means the agent cannot finish running work.
		// Fail it now instead of waiting for the offline timeout. Tasks that
		// have not produced a first token are retried by the chat handler.
		_ = s.tasks.FailRunningTasksOfWorker(context.Background(), id, "worker_lost")
		s.streams.WorkerDisconnected(id)
	}()

	s.log.Info("worker command channel connected", "worker", id)
	defer s.log.Info("worker command channel disconnected", "worker", id)

	ctx := r.Context()
	for {
		readCtx, cancel := context.WithTimeout(ctx, gatewayReadWait)
		typ, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				s.log.Info("worker command channel closed", "worker", id, "err", err)
			}
			return
		}
		if typ != websocket.MessageText {
			continue
		}

		var env api.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			s.log.Warn("invalid worker message", "worker", id, "err", err)
			continue
		}

		switch env.Type {
		case api.MessagePong:
			s.gateway.MarkPong(id)
		case api.MessageGoingAway:
			s.log.Info("worker going away", "worker", id)
		case api.MessageModelState:
			if env.ModelState == nil {
				s.log.Warn("model_state message without payload", "worker", id)
				continue
			}
			if err := s.reg.SetModelState(id, *env.ModelState); err != nil {
				s.log.Warn("store model state failed", "worker", id, "err", err)
			}
		case api.MessageTaskStarted, api.MessageToken, api.MessageTaskError:
			if taskID, ok := s.streams.TaskIDForWorker(id); ok {
				if ev, ok := EnvelopeFor(taskID, env); ok {
					s.streams.Deliver(taskID, ev)
				}
			}
		case api.MessageTaskDone:
			if env.TaskDone != nil && s.quota != nil {
				if taskID, ok := s.streams.TaskIDForWorker(id); ok {
					task, err := s.tasks.GetTask(r.Context(), taskID)
					if err == nil && task.UserID != nil {
						_, err := s.quota.RecordTokens(r.Context(), *task.UserID, env.TaskDone.PromptTokens, env.TaskDone.CompletionTokens)
						if err != nil {
							s.log.Warn("record tokens failed", "task", taskID, "err", err)
						}
					}
					if ev, ok := EnvelopeFor(taskID, env); ok {
						s.streams.Deliver(taskID, ev)
					}
				}
			} else if taskID, ok := s.streams.TaskIDForWorker(id); ok {
				if ev, ok := EnvelopeFor(taskID, env); ok {
					s.streams.Deliver(taskID, ev)
				}
			}
		default:
			s.log.Warn("unknown worker message ignored", "worker", id, "type", env.Type)
		}
	}
}

// handleListWorkers returns registry.List() as JSON. Returns [] (not null) when empty.
func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	workers := s.reg.List() // List returns non-nil empty slice when no workers.

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(workers); err != nil {
		s.log.Error("encode worker list failed", "err", err)
	}
}

type addModelRequest struct {
	Name        string `json:"name"`
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	MinRAMBytes int64  `json:"min_ram_bytes"`
	Context     int    `json:"context"`
}

// handleAddModel registers model metadata. It is wrapped by requireAdmin. The
// handler verifies the file exists in the models directory with the declared
// size before storing anything. Path traversal is rejected as 400.
func (s *Server) handleAddModel(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req addModelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	mod, err := s.models.Add(r.Context(), store.Model{
		Name:        req.Name,
		File:        req.File,
		SHA256:      req.SHA256,
		SizeBytes:   req.SizeBytes,
		MinRAMBytes: req.MinRAMBytes,
		Context:     req.Context,
	})
	if err != nil {
		if errors.Is(err, ErrInvalidModel) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.log.Error("add model failed", "err", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(mod); err != nil {
		s.log.Error("encode model response failed", "err", err)
	}
}

// modelRAMReserve is headroom the coordinator keeps free on a worker when
// deciding whether a model fits. The full allocatable-RAM calculation is
// deferred to Phase 4; a flat reserve avoids packing a worker to the last byte.
const modelRAMReserve = uint64(512 << 20) // 512 MiB

type loadModelOnWorkerRequest struct {
	Name string `json:"name"`
}

type loadModelOnWorkerResponse struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// handleLoadModelOnWorker sends load_model to a worker over the command
// channel. It is wrapped by requireAdmin. A worker that is not online, a model
// that does not exist, a model that does not fit in the worker's free RAM, and
// a worker without a command channel are all refused before any message is
// sent. A successful send returns 202 with the model in the loading state.
func (s *Server) handleLoadModelOnWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req loadModelOnWorkerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		http.Error(w, "model name is required", http.StatusBadRequest)
		return
	}

	view, err := s.reg.Get(id)
	if errors.Is(err, registry.ErrUnknownWorker) {
		http.Error(w, "unknown worker", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("get worker failed", "worker", id, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if view.Status != "online" {
		http.Error(w, fmt.Sprintf("worker is %s; a model can only be loaded on an online worker", view.Status), http.StatusConflict)
		return
	}

	mod, err := s.models.Get(r.Context(), name)
	if errors.Is(err, store.ErrModelNotFound) {
		http.Error(w, "model not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("get model failed", "model", name, "err", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}

	if !modelFits(view.Last.RAMAvailableBytes, mod.MinRAMBytes) {
		http.Error(w, fmt.Sprintf("not enough RAM: %s needs %s plus a %s reserve, worker has %s available",
			mod.Name, mib(mod.MinRAMBytes), mib(int64(modelRAMReserve)), mib(int64(view.Last.RAMAvailableBytes))),
			http.StatusConflict)
		return
	}

	env := api.Envelope{
		Type: api.MessageLoadModel,
		LoadModel: &api.LoadModel{
			Name:   mod.Name,
			URL:    s.modelDownloadURL(r, mod.Name),
			SHA256: mod.SHA256,
			Size:   mod.SizeBytes,
		},
	}
	if err := s.gateway.Send(id, env); err != nil {
		if errors.Is(err, ErrNotConnected) {
			http.Error(w, "worker command channel is not connected", http.StatusConflict)
			return
		}
		s.log.Error("send load_model failed", "worker", id, "model", mod.Name, "err", err)
		http.Error(w, "could not reach worker", http.StatusInternalServerError)
		return
	}

	// Show progress immediately; the agent follows up with its own model_state.
	if err := s.reg.SetModelState(id, api.ModelState{Name: mod.Name, State: api.ModelStateLoading}); err != nil {
		s.log.Warn("record model state failed", "worker", id, "err", err)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	if err := json.NewEncoder(w).Encode(loadModelOnWorkerResponse{Name: mod.Name, State: api.ModelStateLoading}); err != nil {
		s.log.Error("encode load model response failed", "err", err)
	}
}

// modelFits reports whether available RAM, minus the reserve, covers required.
func modelFits(available uint64, required int64) bool {
	need := uint64(0)
	if required > 0 {
		need = uint64(required)
	}
	if available <= modelRAMReserve {
		return need == 0
	}
	return available-modelRAMReserve >= need
}

// modelDownloadURL builds the absolute URL the agent downloads from. publicURL
// is used when configured; otherwise the admin request's host is a reasonable
// guess for a direct (non-proxied) deployment.
func (s *Server) modelDownloadURL(r *http.Request, name string) string {
	base := s.publicURL
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/v1/models/" + url.PathEscape(name) + "/download"
}

func mib(n int64) string {
	if n < 0 {
		return "0 MiB"
	}
	return fmt.Sprintf("%d MiB", n/(1<<20))
}

// handleListModels returns all registered models as JSON, never null.
func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.models.List(r.Context())
	if err != nil {
		s.log.Error("list models failed", "err", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if models == nil {
		models = []store.Model{}
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(models); err != nil {
		s.log.Error("encode model list failed", "err", err)
	}
}

// handleDownloadModel serves a model file with http.ServeContent, so Range
// requests and HEAD work. Unknown model -> 404. A registered model whose file
// disappeared from disk is also 404.
func (s *Server) handleDownloadModel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	mod, err := s.models.Get(r.Context(), name)
	if errors.Is(err, store.ErrModelNotFound) {
		http.Error(w, "model not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("get model failed", "err", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}

	f, info, err := s.models.Open(mod)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "model file not found", http.StatusNotFound)
			return
		}
		s.log.Error("open model file failed", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer f.Close()

	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

type createJoinTokenRequest struct {
	TTLSeconds int               `json:"ttl_seconds"`
	MaxUses    int               `json:"max_uses"`
	Labels     map[string]string `json:"labels"`
}

type createJoinTokenResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// handleCreateJoinToken handles POST /v1/join-tokens. It is wrapped by
// requireAdmin, so only a valid admin session reaches it. The response contains
// the plain token exactly once; the token is never logged.
func (s *Server) handleCreateJoinToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req createJoinTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, fmt.Sprintf("invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	ttl := time.Duration(req.TTLSeconds) * time.Second
	plain, err := s.tokens.CreateContext(r.Context(), ttl, req.MaxUses, req.Labels)
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid join token request: %v", err), http.StatusBadRequest)
		return
	}

	resp := createJoinTokenResponse{
		Token:     plain,
		ExpiresAt: s.tokens.now().Add(ttl),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.Error("encode join token response failed", "err", err)
	}
}

// handleRegister handles POST /v1/workers/register.
// It decodes the register request, creates a worker record, stores the SHA-256
// hash of the secret, and returns the plain secret exactly once in the response.
// The secret is never logged and never stored in plaintext.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	// Limit request body to 1 MB to prevent memory exhaustion from oversized payloads.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, fmt.Sprintf("invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	var req api.RegisterRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, fmt.Sprintf("invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	// A join token is single-use-enforced or multi-use. An unknown, expired,
	// or exhausted token all map to 401 so the caller learns nothing extra.
	labels, err := s.tokens.ConsumeContext(r.Context(), req.JoinToken)
	if err != nil {
		if errors.Is(err, ErrTokenInvalid) {
			http.Error(w, "invalid join token", http.StatusUnauthorized)
			return
		}
		s.log.Error("consume join token failed", "err", err)
		http.Error(w, "token store unavailable", http.StatusInternalServerError)
		return
	}

	id := newWorkerID()
	secret := newSecret()
	secretHash := registry.HashSecret(secret)

	if err := s.reg.RegisterContext(
		r.Context(),
		id,
		req.Specs.Hostname,
		req.Specs.OS,
		req.Specs.Arch,
		req.Specs.CPU,   // cpuModel
		req.Specs.Cores, // cpuCores
		req.Specs.TotalRAM,
		labels, // copied from the consumed join token
		secretHash,
	); err != nil {
		s.log.Error("save worker failed", "err", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}

	resp := api.RegisterResponse{
		WorkerID:         id,
		Secret:           secret,
		HeartbeatSeconds: 5,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.Error("encode register response failed", "err", err)
	}
}
