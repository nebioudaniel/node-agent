package coordinator

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
)

// Server holds the dependencies for coordinator HTTP handlers.
type Server struct {
	reg    *registry.Registry
	tokens *TokenStore
	admin  *AdminAuth
	log    *slog.Logger
}

// NewHandler builds the coordinator HTTP mux with the heartbeat, register,
// admin login, worker list, and join-token routes. The registry, token store,
// and admin auth are injected so they can be shared and tested independently.
// An AdminAuth built from an empty password refuses every admin login.
func NewHandler(reg *registry.Registry, tokens *TokenStore, admin *AdminAuth) http.Handler {
	s := &Server{
		reg:    reg,
		tokens: tokens,
		admin:  admin,
		log:    slog.Default(),
	}
	mux := http.NewServeMux()
	// POST /v1/workers/{id}/heartbeat is wrapped by requireWorker authentication.
	mux.HandleFunc("POST /v1/workers/{id}/heartbeat", s.requireWorker(s.handleHeartbeat))
	mux.HandleFunc("POST /v1/workers/register", s.handleRegister)
	mux.HandleFunc("POST /v1/admin/login", s.handleAdminLogin)
	// The worker list and join-token creation are admin-only.
	mux.HandleFunc("GET /v1/workers", s.requireAdmin(s.handleListWorkers))
	mux.HandleFunc("POST /v1/join-tokens", s.requireAdmin(s.handleCreateJoinToken))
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

// requireAdmin is HTTP middleware that requires a valid admin session cookie.
// It returns 401 with a generic message when the cookie is missing, unknown, or
// expired. The session id is never logged.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(adminSessionCookie)
		if err != nil || s.admin == nil || !s.admin.ValidSession(cookie.Value) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

type adminLoginRequest struct {
	Password string `json:"password"`
}

// handleAdminLogin verifies {"password":"..."} against the bcrypt hash and, on
// success, sets an HttpOnly, SameSite=Lax session cookie. Every failed attempt
// returns the same 401 message after a small delay. The password, hash, and
// session id are never logged.
func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req adminLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	var (
		id        string
		expiresAt time.Time
		ok        bool
	)
	if s.admin != nil {
		id, expiresAt, ok = s.admin.StartSession(req.Password)
	}
	if !ok {
		time.Sleep(adminFailureDelay)
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     adminSessionCookie,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  expiresAt,
		MaxAge:   int(adminSessionTTL / time.Second),
	})

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"ok": true}); err != nil {
		s.log.Error("encode admin login response failed", "err", err)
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

// handleListWorkers returns registry.List() as JSON. Returns [] (not null) when empty.
func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	workers := s.reg.List() // List returns non-nil empty slice when no workers.

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(workers); err != nil {
		s.log.Error("encode worker list failed", "err", err)
	}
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
