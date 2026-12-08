package coordinator

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

const chatTestSecret = "chat-worker-secret"

type chatEnv struct {
	h       http.Handler
	cookie  *http.Cookie
	reg     *registry.Registry
	gw      *Gateway
	ws      *fakeWS
	tasks   *store.MemoryTaskStore
	streams *TaskStreams
	setNow  func(time.Time)
}

func newChatEnv(t *testing.T) *chatEnv {
	t.Helper()

	dir := t.TempDir()
	content := []byte(strings.Repeat("chat-model", 100)) // 1000 bytes
	if err := os.WriteFile(filepath.Join(dir, "tiny.gguf"), content, 0o644); err != nil {
		t.Fatalf("write model file: %v", err)
	}
	sum := sha256.Sum256(content)

	now := time.Now()
	reg := registry.New(func() time.Time { return now })
	if err := reg.Register("wrk_chat", "chat-host", "darwin", "arm64", "cpu", 8,
		8_000_000_000, nil, registry.HashSecret(chatTestSecret)); err != nil {
		t.Fatalf("register worker: %v", err)
	}
	reg.RecordHeartbeat("wrk_chat", api.Heartbeat{
		WorkerID:          "wrk_chat",
		CPUPercent:        5,
		RAMTotalBytes:     8_000_000_000,
		RAMAvailableBytes: 7_000_000_000,
		LoadedModels:      []string{"tiny"},
	})

	models := NewModelService(store.NewMemoryModelStore(), dir)
	if _, err := models.Add(context.Background(), store.Model{
		Name:        "tiny",
		File:        "tiny.gguf",
		SHA256:      hex.EncodeToString(sum[:]),
		SizeBytes:   int64(len(content)),
		MinRAMBytes: 1_000_000,
		Context:     4096,
	}); err != nil {
		t.Fatalf("add model: %v", err)
	}

	users, sessions, cookie := newTestAuth(t)
	gw := NewGateway(nil)
	gw.pingFor = time.Hour
	ws := newFakeWS()
	gw.Attach("wrk_chat", ws)

	tasks := store.NewMemoryTaskStore()
	streams := NewTaskStreams()
	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models, gw,
		WithTasks(tasks), WithStreams(streams), WithChatTimeout(time.Second),
		WithPublicURL("http://coordinator.test"))

	return &chatEnv{
		h:       h,
		cookie:  cookie,
		reg:     reg,
		gw:      gw,
		ws:      ws,
		tasks:   tasks,
		streams: streams,
		setNow:  func(t time.Time) { now = t },
	}
}

// addWorker registers a second online worker and attaches it to the same
// Gateway. A higher CPU value gives it a lower score than the first worker, so
// it is only picked after a retry.
func (e *chatEnv) addWorker(t *testing.T, id, host string, cpu float64) *fakeWS {
	t.Helper()
	if err := e.reg.Register(id, host, "darwin", "arm64", "cpu", 8,
		8_000_000_000, nil, registry.HashSecret("second-worker-secret")); err != nil {
		t.Fatalf("register second worker: %v", err)
	}
	e.reg.RecordHeartbeat(id, api.Heartbeat{
		WorkerID:          id,
		CPUPercent:        cpu,
		RAMTotalBytes:     8_000_000_000,
		RAMAvailableBytes: 7_000_000_000,
		LoadedModels:      []string{"tiny"},
	})
	ws := newFakeWS()
	e.gw.Attach(id, ws)
	return ws
}

func (e *chatEnv) request(t *testing.T, body string) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://coordinator.test/v1/chat/completions",
		strings.NewReader(body))
	req.AddCookie(e.cookie)
	return req, httptest.NewRecorder()
}

func waitRunTask(t *testing.T, ws *fakeWS) api.RunTask {
	t.Helper()
	var found *api.RunTask
	waitFor(t, 2*time.Second, "run_task command", func() bool {
		for _, env := range ws.envelopes(t) {
			if env.Type == api.MessageRunTask && env.RunTask != nil {
				cp := *env.RunTask
				found = &cp
				return true
			}
		}
		return false
	})
	return *found
}

func hasEnvelope(t *testing.T, ws *fakeWS, typ string) bool {
	t.Helper()
	for _, env := range ws.envelopes(t) {
		if env.Type == typ {
			return true
		}
	}
	return false
}

func streamLines(t *testing.T, resp *http.Response) <-chan string {
	t.Helper()
	lines := make(chan string, 100)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	return lines
}

func readData(t *testing.T, lines <-chan string) string {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("SSE stream ended before the expected data line")
			}
			if line == "" {
				continue // blank line separating SSE frames
			}
			if !strings.HasPrefix(line, "data: ") {
				t.Fatalf("line = %q, want a data line", line)
			}
			return strings.TrimPrefix(line, "data: ")
		case <-deadline:
			t.Fatal("timed out waiting for an SSE data line")
			return ""
		}
	}
}

func TestChatSSEStreamsTokensOneByOne(t *testing.T) {
	env := newChatEnv(t)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	body := `{"model":"tiny","messages":[{"role":"user","content":"hi"}],"max_tokens":16}`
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
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", got)
	}
	if got := resp.Header.Get("Connection"); got != "keep-alive" {
		t.Errorf("Connection = %q, want keep-alive", got)
	}

	lines := streamLines(t, resp)
	if got := readData(t, lines); got != `{"worker":"chat-host"}` {
		t.Errorf("first event = %s, want the worker name", got)
	}

	rt := waitRunTask(t, env.ws)
	if rt.Model != "tiny" || rt.MaxTokens != 16 || len(rt.Messages) != 1 {
		t.Errorf("run_task = %+v, want tiny / 16 / one message", rt)
	}
	if rt.TaskID == "" {
		t.Fatal("run_task has no task id")
	}

	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "token", Text: "one"})
	first := readData(t, lines)
	if !strings.Contains(first, `"content":"one"`) {
		t.Errorf("first token frame = %s, want content one", first)
	}

	// The first token was flushed before the second one was produced.
	timer := time.NewTimer(80 * time.Millisecond)
	defer timer.Stop()
waitQuiet:
	for {
		select {
		case line := <-lines:
			if line != "" {
				t.Fatalf("received %q before the second token was sent", line)
			}
		case <-timer.C:
			break waitQuiet
		}
	}

	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "token", Text: "two"})
	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "done", PromptTokens: 3, CompletionTokens: 2})
	if second := readData(t, lines); !strings.Contains(second, `"content":"two"`) {
		t.Errorf("second token frame = %s, want content two", second)
	}
	if done := readData(t, lines); done != "[DONE]" {
		t.Errorf("last frame = %s, want [DONE]", done)
	}

	task, ok := env.tasks.Task(rt.TaskID)
	if !ok {
		t.Fatal("task was not stored")
	}
	if task.Status != "done" || task.CompletionTokens != 2 || task.PromptTokens != 3 {
		t.Errorf("task = %+v, want done with token counts", task)
	}
}

func TestChatNoCapacityReturns503Immediately(t *testing.T) {
	env := newChatEnv(t)
	env.setNow(time.Now().Add(2 * registry.OfflineAfter))

	start := time.Now()
	req, rec := env.request(t, `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`)
	env.h.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %q", rec.Code, rec.Body.String())
	}
	if time.Since(start) > time.Second {
		t.Errorf("no-capacity response took %s, want an immediate answer", time.Since(start))
	}
	var body chatError
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Error != "no capacity" {
		t.Errorf("error = %q, want no capacity", body.Error)
	}
	if got := len(env.ws.envelopes(t)); got != 0 {
		t.Errorf("sent %d commands with no capacity, want 0", got)
	}
}

func TestChatClientDisconnectCancelsTask(t *testing.T) {
	env := newChatEnv(t)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	ctx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	body := `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(body))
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
	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "token", Text: "hello"})
	readData(t, lines)

	cancelRequest()
	waitFor(t, 3*time.Second, "cancel_task command", func() bool {
		return hasEnvelope(t, env.ws, api.MessageCancelTask)
	})
	waitFor(t, 3*time.Second, "task to be cancelled", func() bool {
		task, ok := env.tasks.Task(rt.TaskID)
		return ok && task.Status == "cancelled"
	})
}

func TestChatValidationAndAuth(t *testing.T) {
	env := newChatEnv(t)

	tests := []struct {
		name   string
		body   string
		cookie bool
		want   int
	}{
		{"invalid JSON", `{`, true, http.StatusBadRequest},
		{"empty messages", `{"model":"tiny","messages":[]}`, true, http.StatusBadRequest},
		{"max tokens above cap", `{"model":"tiny","messages":[{"role":"user","content":"hi"}],"max_tokens":99999}`, true, http.StatusBadRequest},
		{"unknown model", `{"model":"missing","messages":[{"role":"user","content":"hi"}]}`, true, http.StatusNotFound},
		{"no admin session", `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`, false, http.StatusUnauthorized},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, rec := env.request(t, tc.body)
			if !tc.cookie {
				req.Header.Del("Cookie")
			}
			env.h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d; body = %q", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

type noFlushWriter struct{ http.ResponseWriter }

func TestChatRequiresFlusher(t *testing.T) {
	env := newChatEnv(t)
	req, rec := env.request(t, `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`)
	env.h.ServeHTTP(noFlushWriter{rec}, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500; body = %q", rec.Code, rec.Body.String())
	}
}

func TestStreamEventRouting(t *testing.T) {
	streams := NewTaskStreams()
	ts := NewTaskStream("tsk_1", "wrk_chat")
	streams.Add(ts)

	if taskID, ok := streams.TaskIDForWorker("wrk_chat"); !ok || taskID != "tsk_1" {
		t.Fatalf("TaskIDForWorker = %q, %v", taskID, ok)
	}
	if !streams.Deliver("tsk_1", StreamEvent{Kind: "token", Text: "hi"}) {
		t.Fatal("Deliver could not reach the stream")
	}
	select {
	case ev := <-ts.Events():
		if ev.Kind != "token" || ev.Text != "hi" {
			t.Errorf("event = %+v, want token hi", ev)
		}
	default:
		t.Fatal("delivered event was not on the stream")
	}

	if streams.WorkerDisconnected("wrk_chat") != true {
		t.Fatal("WorkerDisconnected did not end an active stream")
	}
	select {
	case ev := <-ts.Events():
		if ev.Kind != "error" || ev.Error != "worker_lost" {
			t.Errorf("event = %+v, want worker_lost", ev)
		}
	default:
		t.Fatal("worker_lost event was not delivered")
	}
}
