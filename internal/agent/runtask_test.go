package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"node-agent/internal/agent/runtime"
	"node-agent/internal/api"
)

func sseServer(t *testing.T, tokens []string, delay time.Duration) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []any  `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !body.Stream || body.Model == "" || len(body.Messages) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		for _, token := range tokens {
			_, _ = w.Write([]byte("data: " + mustSSE(t, token) + "\n\n"))
			flusher.Flush()
			if delay > 0 {
				time.Sleep(delay)
			}
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		flusher.Flush()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func mustSSE(t *testing.T, token string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": token}}},
	})
	if err != nil {
		t.Fatalf("marshal token: %v", err)
	}
	return string(b)
}

func runTaskEnvelope() api.Envelope {
	return api.Envelope{
		Type: api.MessageRunTask,
		RunTask: &api.RunTask{
			TaskID:    "tsk_test",
			Model:     "tiny",
			Messages:  []any{map[string]any{"role": "user", "content": "hi"}},
			MaxTokens: 16,
		},
	}
}

func TestAgentRunTaskRelaysTokens(t *testing.T) {
	srv := sseServer(t, []string{"hello ", "world"}, 0)
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sup := &fakeSupervisor{state: runtime.StateReady, model: "tiny", baseURL: srv.URL}
	h.SetModelRuntime(&fakeModelStore{}, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)
	h.Handle(context.Background(), runTaskEnvelope())

	waitUntil(t, 3*time.Second, "task_done report", func() bool {
		envs := sender.all()
		return len(envs) > 0 && envs[len(envs)-1].Type == api.MessageTaskDone
	})

	envs := sender.all()
	var types []string
	for _, env := range envs {
		types = append(types, env.Type)
	}
	want := []string{
		api.MessageTaskStarted,
		api.MessageToken, api.MessageToken,
		api.MessageTaskDone,
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("message types = %v, want %v", types, want)
	}
	if envs[1].Token.Text != "hello " || envs[2].Token.Text != "world" {
		t.Errorf("tokens = %q, %q", envs[1].Token.Text, envs[2].Token.Text)
	}
	if envs[3].TaskDone == nil || envs[3].TaskDone.CompletionTokens != 2 || envs[3].TaskDone.PromptTokens < 1 {
		t.Errorf("task_done = %+v, want two completion tokens", envs[3].TaskDone)
	}
}

func TestAgentRunTaskWithoutReadyModelFails(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	h.SetModelRuntime(&fakeModelStore{}, &fakeSupervisor{state: runtime.StateStopped})

	sender := &captureSender{}
	h.SetSender(sender.send)
	h.Handle(context.Background(), runTaskEnvelope())

	envs := sender.all()
	if len(envs) != 1 || envs[0].Type != api.MessageTaskError {
		t.Fatalf("reports = %+v, want one task_error", envs)
	}
	if !strings.Contains(envs[0].TaskError.Error, "no model is ready") {
		t.Errorf("error = %q, want a not-ready message", envs[0].TaskError.Error)
	}
}

func TestAgentCancelTaskStopsStream(t *testing.T) {
	srv := sseServer(t, []string{"slow ", "tokens"}, 200*time.Millisecond)
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sup := &fakeSupervisor{state: runtime.StateReady, model: "tiny", baseURL: srv.URL}
	h.SetModelRuntime(&fakeModelStore{}, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)
	h.Handle(context.Background(), runTaskEnvelope())

	waitUntil(t, 3*time.Second, "first token", func() bool {
		for _, env := range sender.all() {
			if env.Type == api.MessageToken {
				return true
			}
		}
		return false
	})
	h.Handle(context.Background(), api.Envelope{
		Type:       api.MessageCancelTask,
		CancelTask: &api.CancelTask{TaskID: "tsk_test"},
	})

	waitUntil(t, 3*time.Second, "cancelled report", func() bool {
		for _, env := range sender.all() {
			if env.Type == api.MessageTaskError && strings.Contains(env.TaskError.Error, "cancelled") {
				return true
			}
		}
		return false
	})
}
