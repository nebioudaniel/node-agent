package coordinator

import "net/http"

// handleHealthz is an unauthenticated liveness probe. It returns no worker,
// task, or model data: container orchestrators and load balancers need a cheap
// "is the process serving HTTP?" check, not a status report. Readiness is
// intentionally not represented here because the coordinator can serve admin
// traffic even when no worker is online.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}
