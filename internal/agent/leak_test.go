package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"node-agent/internal/agent/runtime"
	"node-agent/internal/api"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func TestAgentRunTaskDoesNotLogPromptOrAnswer(t *testing.T) {
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))

	promptMarker := "PROMPT_MARKER_b731"
	answerMarker := "ANSWER_MARKER_44e0"
	srv := sseServer(t, []string{answerMarker}, 0)

	h := NewCommandHandler("http://127.0.0.1:9090", logger)
	sup := &fakeSupervisor{state: runtime.StateReady, model: "tiny", baseURL: srv.URL}
	h.SetModelRuntime(&fakeModelStore{}, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)

	env := runTaskEnvelope()
	env.RunTask.Messages = []any{map[string]string{"role": "user", "content": promptMarker}}
	h.Handle(context.Background(), env)

	waitUntil(t, 3*time.Second, "task_done", func() bool {
		for _, e := range sender.all() {
			if e.Type == api.MessageTaskDone {
				return true
			}
		}
		return false
	})

	all := logs.String()
	if strings.Contains(all, promptMarker) {
		t.Errorf("prompt marker appeared in agent logs: %s", all)
	}
	if strings.Contains(all, answerMarker) {
		t.Errorf("answer marker appeared in agent logs: %s", all)
	}
	if all != "" {
		t.Errorf("a successful task should not log at all, got %q", all)
	}
}
