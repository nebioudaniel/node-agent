package coordinator

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedWriter struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func waitLogContains(t *testing.T, w *lockedWriter, want string) {
	t.Helper()
	waitFor(t, 3*time.Second, "log line "+want, func() bool {
		return strings.Contains(w.String(), want)
	})
}

func captureDefaultLog(t *testing.T) *lockedWriter {
	t.Helper()
	w := &lockedWriter{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return w
}

func TestChatDoesNotLogPromptOrAnswer(t *testing.T) {
	logs := captureDefaultLog(t)
	env := newChatEnv(t)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	promptMarker := "PROMPT_MARKER_8842a1"
	answerMarker := "ANSWER_MARKER_5521de"
	body := fmt.Sprintf(`{"model":"tiny","messages":[{"role":"user","content":"%s"}]}`, promptMarker)

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.AddCookie(env.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post chat: %v", err)
	}
	defer resp.Body.Close()
	lines := streamLines(t, resp)
	readData(t, lines) // worker event

	rt := waitRunTask(t, env.ws)
	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "token", Text: answerMarker})
	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "done", CompletionTokens: 1})
	if got := readData(t, lines); !strings.Contains(got, answerMarker) {
		t.Errorf("SSE answer = %q, want the marker to reach the client", got)
	}
	if got := readData(t, lines); got != "[DONE]" {
		t.Errorf("last frame = %q, want [DONE]", got)
	}
	waitLogContains(t, logs, "task done")

	all := logs.String()
	if strings.Contains(all, promptMarker) {
		t.Errorf("prompt marker appeared in logs")
	}
	if strings.Contains(all, answerMarker) {
		t.Errorf("answer marker appeared in logs")
	}
}

func TestChatDoesNotLogWorkerErrorContent(t *testing.T) {
	logs := captureDefaultLog(t)
	env := newChatEnv(t)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	marker := "ERROR_MARKER_1c77aa"
	body := `{"model":"tiny","messages":[{"role":"user","content":"hello"}]}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.AddCookie(env.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post chat: %v", err)
	}
	defer resp.Body.Close()
	lines := streamLines(t, resp)
	readData(t, lines)
	rt := waitRunTask(t, env.ws)

	// A buggy worker echoes content inside an error string. The client should
	// still see it, but the coordinator must log only a category.
	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "error", Error: "failed on " + marker})
	_, data := readEvent(t, lines)
	if !strings.Contains(data, marker) {
		t.Errorf("error frame = %q, want the worker's message for the client", data)
	}
	waitLogContains(t, logs, "task failed")

	all := logs.String()
	if strings.Contains(all, marker) {
		t.Errorf("worker error content appeared in logs")
	}
	if !strings.Contains(all, "reason=worker_error") {
		t.Errorf("logs = %q, want a classified reason", all)
	}
}

func TestErrorCodeCategories(t *testing.T) {
	tests := map[string]string{
		"worker_lost":               "worker_lost",
		"request cancelled by user": "cancelled",
		"timeout waiting for token": "timeout",
		"no model is ready":         "no_model",
		"no capacity":               "no_capacity",
		"something PROMPT_TEXT":     "worker_error",
	}
	for in, want := range tests {
		if got := errorCode(in); got != want {
			t.Errorf("errorCode(%q) = %q, want %q", in, got, want)
		}
	}
}
