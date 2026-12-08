package coordinator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/scheduler"
	"node-agent/internal/coordinator/store"
)

const chatMaxTokensCap = 4096

type chatRequest struct {
	Model     string `json:"model"`
	Messages  []any  `json:"messages"`
	MaxTokens int    `json:"max_tokens"`
}

type chatError struct {
	Error string `json:"error"`
}

func newTaskID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return "tsk_" + hex.EncodeToString(b)
}

// handleChat implements POST /v1/chat/completions. It is wrapped by
// requireAdmin; the admin session stands in for a real user session until
// Phase 5. The response is SSE: a worker event, token deltas, then [DONE].
// No message content is ever logged.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeChatError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeChatError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Model == "" || len(req.Messages) == 0 {
		writeChatError(w, http.StatusBadRequest, "model and messages are required")
		return
	}
	if req.MaxTokens < 0 || req.MaxTokens > chatMaxTokensCap {
		writeChatError(w, http.StatusBadRequest, fmt.Sprintf("max_tokens must be between 0 and %d", chatMaxTokensCap))
		return
	}

	mod, err := s.models.Get(r.Context(), req.Model)
	if errors.Is(err, store.ErrModelNotFound) {
		writeChatError(w, http.StatusNotFound, "model not found")
		return
	}
	if err != nil {
		s.log.Error("get model for chat failed", "err", err)
		writeChatError(w, http.StatusInternalServerError, "storage unavailable")
		return
	}

	views := s.reg.List()
	names := make(map[string]string, len(views))
	for _, v := range views {
		names[v.ID] = v.Hostname
	}
	viewValues := make([]registry.View, 0, len(views))
	for _, v := range views {
		viewValues = append(viewValues, *v)
	}
	cands := scheduler.FromViews(viewValues)
	model := scheduler.Model{Name: mod.Name, MinRAMBytes: uint64(mod.MinRAMBytes)}
	chosen, ok := scheduler.Pick(cands, model)
	if !ok {
		writeChatError(w, http.StatusServiceUnavailable, "no capacity")
		return
	}
	score := float64(0)
	for _, c := range cands {
		if c.ID == chosen {
			score = scheduler.Score(c, model)
		}
	}

	// Quota checks before creating the task.
	if s.quota != nil {
		user := s.currentUser(r)
		if user != nil {
			// Per-user daily token limit (estimate using requested max_tokens).
			q, err := s.quota.GetQuota(r.Context(), user.ID)
			if err != nil {
				s.log.Error("get quota failed", "user", user.ID, "err", err)
				writeChatError(w, http.StatusInternalServerError, "quota check failed")
				return
			}
			if q.DailyTokenLimit > 0 && q.DailyTokensUsed+req.MaxTokens > q.DailyTokenLimit {
				writeChatError(w, http.StatusTooManyRequests, "daily token limit exceeded")
				return
			}
			// Per-user max concurrent tasks.
			concurrent, err := s.quota.CountConcurrentTasks(r.Context(), user.ID)
			if err != nil {
				s.log.Error("count concurrent tasks failed", "user", user.ID, "err", err)
				writeChatError(w, http.StatusInternalServerError, "quota check failed")
				return
			}
			if q.MaxConcurrentTasks > 0 && concurrent >= q.MaxConcurrentTasks {
				writeChatError(w, http.StatusTooManyRequests, "max concurrent tasks exceeded")
				return
			}
		}
	}

	taskID := newTaskID()
	task := store.Task{
		ID:        taskID,
		Model:     mod.Name,
		Status:    "queued",
		WorkerID:  chosen,
		CreatedAt: time.Now(),
	}
	if err := s.tasks.CreateTask(r.Context(), task); err != nil {
		s.log.Error("create task failed", "task", taskID, "err", err)
		writeChatError(w, http.StatusInternalServerError, "could not create task")
		return
	}

	// Log the decision, never the messages. This is the audit trail operators
	// use to understand which worker answered a request.
	s.log.Info("scheduling decision", "task", taskID, "worker", chosen,
		"worker_name", names[chosen], "score", score, "candidates", len(cands))

	if err := s.tasks.SetTaskStatus(r.Context(), taskID, "queued", "assigned"); err != nil {
		s.log.Error("assign task failed", "task", taskID, "err", err)
		writeChatError(w, http.StatusServiceUnavailable, "no capacity")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		_ = s.tasks.SetTaskStatus(context.Background(), taskID, "assigned", "failed")
		writeChatError(w, http.StatusInternalServerError, "streaming is not supported by this server")
		return
	}

	stream := NewTaskStream(taskID, chosen)
	s.streams.Add(stream)
	defer func() {
		stream.Close()
		s.streams.Remove(taskID)
	}()

	// retryOn moves one assigned task to another worker before any token has
	// been shown. The client only sees a short delay; the failed worker is
	// excluded from the next Pick.
	retryOn := func(failed string) (string, bool) {
		next, ok := scheduler.PickExcluding(cands, model, map[string]bool{failed: true})
		if !ok {
			return "", false
		}
		if err := s.tasks.SetTaskWorker(context.Background(), taskID, next); err != nil {
			s.log.Warn("retry assignment failed", "task", taskID, "err", err)
			return "", false
		}
		s.streams.Remove(taskID)
		chosen = next
		stream.WorkerID = next
		s.streams.Add(stream)
		if err := s.sendTask(next, taskID, mod.Name, req.Messages, req.MaxTokens); err != nil {
			s.log.Warn("retry send failed", "task", taskID, "worker", next, "err", err)
			return "", false
		}
		var retryScore float64
		for _, c := range cands {
			if c.ID == next {
				retryScore = scheduler.Score(c, model)
			}
		}
		s.log.Info("retrying task on another worker", "task", taskID,
			"from", failed, "to", next, "score", retryScore, "candidates", len(cands))
		return next, true
	}

	if err := s.sendTask(chosen, taskID, mod.Name, req.Messages, req.MaxTokens); err != nil {
		s.log.Warn("send run_task failed", "task", taskID, "worker", chosen, "err", err)
		_ = s.tasks.SetTaskStatus(context.Background(), taskID, "assigned", "failed")
		writeChatError(w, http.StatusServiceUnavailable, "no capacity")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	writeSSE(w, flusher, "", mustJSON(map[string]string{"worker": names[chosen]}))
	flusher.Flush()

	status := "assigned"
	started := false
	retried := false
	firstToken := time.NewTimer(s.chatFirstToken)
	defer firstToken.Stop()

	for {
		select {
		case <-r.Context().Done():
			// The browser closed (or the Stop button aborted). Ask the worker
			// to stop and end the task without waiting for a reaper.
			_ = s.gateway.Send(chosen, api.Envelope{
				Type:       api.MessageCancelTask,
				CancelTask: &api.CancelTask{TaskID: taskID},
			})
			_ = s.tasks.SetTaskStatus(context.Background(), taskID, status, "cancelled")
			return

		case <-firstToken.C:
			if !started {
				writeSSE(w, flusher, "error", mustJSON(map[string]string{"error": "timeout waiting for first token"}))
				_ = s.tasks.SetTaskStatus(context.Background(), taskID, status, "failed")
				return
			}

		case ev, open := <-stream.Events():
			if !open {
				return
			}

			switch ev.Kind {
			case "started", "token":
				if !started {
					started = true
					if !firstToken.Stop() {
						<-firstToken.C
					}
					if err := s.tasks.SetTaskStatus(r.Context(), taskID, "assigned", "running"); err != nil {
						s.log.Warn("mark task running failed", "task", taskID, "err", err)
					}
					status = "running"
				}
				if ev.Kind == "token" {
					writeSSE(w, flusher, "", mustJSON(map[string]any{
						"choices": []any{map[string]any{
							"delta": map[string]any{"content": ev.Text},
						}},
					}))
				}

			case "done":
				if !started {
					started = true
					if err := s.tasks.SetTaskStatus(r.Context(), taskID, "assigned", "running"); err == nil {
						status = "running"
					}
				}
				// Persist the terminal task state BEFORE emitting [DONE], so a
				// client that reads the task store after [DONE] never sees a
				// stale "running". (Fixes a count=50/-cpu 1 race in
				// TestChatSSEStreamsTokensOneByOne.)
				if err := s.tasks.SetTaskResult(context.Background(), taskID, ev.PromptTokens, ev.CompletionTokens); err != nil {
					s.log.Warn("mark task done failed", "task", taskID, "err", err)
				}
				writeSSE(w, flusher, "", "[DONE]")
				s.log.Info("task done", "task", taskID, "worker", chosen,
					"prompt_tokens", ev.PromptTokens, "completion_tokens", ev.CompletionTokens)
				return

			case "error":
				// Before the first token, one retry on a different worker is
				// invisible to the client apart from the delay. Once tokens
				// have been shown, an error must end the stream instead.
				if !started && !retried {
					retried = true
					if next, ok := retryOn(chosen); ok {
						writeSSE(w, flusher, "", mustJSON(map[string]string{"worker": names[next]}))
						continue
					}
				}
				writeSSE(w, flusher, "error", mustJSON(map[string]string{"error": ev.Error}))
				_ = s.tasks.SetTaskStatus(context.Background(), taskID, status, "failed")
				// ev.Error is supplied by a worker. Send it to the user, but
				// never log it verbatim: a buggy worker could echo prompt or
				// answer text in an error string.
				s.log.Warn("task failed", "task", taskID, "worker", chosen, "reason", errorCode(ev.Error))
				return
			}
		}
	}
}

func (s *Server) sendTask(workerID, taskID, model string, messages []any, maxTokens int) error {
	return s.gateway.Send(workerID, api.Envelope{
		Type: api.MessageRunTask,
		RunTask: &api.RunTask{
			TaskID:    taskID,
			Model:     model,
			Messages:  messages,
			MaxTokens: maxTokens,
		},
	})
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event, data string) {
	if event != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", event)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"error":"encoding failed"}`
	}
	return string(b)
}

// errorCode reduces a worker-supplied error string to a small, fixed set of
// categories for logs. The full string still goes to the HTTP client as an SSE
// error frame; it is deliberately not logged or persisted.
func errorCode(reason string) string {
	r := strings.ToLower(reason)
	switch {
	case strings.Contains(r, "worker_lost"):
		return "worker_lost"
	case strings.Contains(r, "cancel"):
		return "cancelled"
	case strings.Contains(r, "timeout"):
		return "timeout"
	case strings.Contains(r, "no model"):
		return "no_model"
	case strings.Contains(r, "capacity"):
		return "no_capacity"
	default:
		return "worker_error"
	}
}

func writeChatError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(chatError{Error: message})
}
