package coordinator

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"node-agent/internal/coordinator/store"
)

const chatFailureBody = `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`

func startChat(t *testing.T, env *chatEnv, srvURL string) (*http.Response, <-chan string, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srvURL+"/v1/chat/completions",
		strings.NewReader(chatFailureBody))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.AddCookie(env.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post chat: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	return resp, streamLines(t, resp), cancel
}

func readEvent(t *testing.T, lines <-chan string) (string, string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	event := ""
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stream ended before the error event")
			}
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "event: ") {
				event = strings.TrimPrefix(line, "event: ")
				continue
			}
			if strings.HasPrefix(line, "data: ") {
				if event == "" {
					t.Fatalf("data line %q came without an event", line)
				}
				return event, strings.TrimPrefix(line, "data: ")
			}
		case <-deadline:
			t.Fatal("timed out waiting for an SSE event")
			return "", ""
		}
	}
}

func TestChatRetriesBeforeFirstToken(t *testing.T) {
	env := newChatEnv(t)
	secondWS := env.addWorker(t, "wrk_second", "second-host", 50)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	resp, lines, cancel := startChat(t, env, srv.URL)
	defer resp.Body.Close()
	defer cancel()
	if got := readData(t, lines); got != `{"worker":"chat-host"}` {
		t.Fatalf("first worker event = %s", got)
	}

	first := waitRunTask(t, env.ws)
	env.streams.Deliver(first.TaskID, StreamEvent{Kind: "error", Error: "worker failed before first token"})

	second := waitRunTask(t, secondWS)
	if second.TaskID != first.TaskID {
		t.Fatalf("retry task id = %q, want %q", second.TaskID, first.TaskID)
	}
	if got := readData(t, lines); got != `{"worker":"second-host"}` {
		t.Fatalf("retry worker event = %s, want second-host", got)
	}

	env.streams.Deliver(second.TaskID, StreamEvent{Kind: "token", Text: "from second"})
	env.streams.Deliver(second.TaskID, StreamEvent{Kind: "done", CompletionTokens: 1})
	if got := readData(t, lines); !strings.Contains(got, "from second") {
		t.Errorf("token frame = %s", got)
	}
	if got := readData(t, lines); got != "[DONE]" {
		t.Errorf("last frame = %s, want [DONE]", got)
	}

	waitFor(t, 2*time.Second, "retried task to be done", func() bool {
		task, ok := env.tasks.Task(first.TaskID)
		return ok && task.Status == "done"
	})
	task, _ := env.tasks.Task(first.TaskID)
	if task.WorkerID != "wrk_second" {
		t.Errorf("task = %+v, want done on wrk_second", task)
	}
}

func TestChatWorkerLostMidAnswerEndsStream(t *testing.T) {
	env := newChatEnv(t)
	secondWS := env.addWorker(t, "wrk_second", "second-host", 50)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	resp, lines, cancel := startChat(t, env, srv.URL)
	defer resp.Body.Close()
	defer cancel()
	readData(t, lines) // worker event
	rt := waitRunTask(t, env.ws)

	env.streams.Deliver(rt.TaskID, StreamEvent{Kind: "token", Text: "partial"})
	readData(t, lines)

	// The worker's command socket closed while it was streaming.
	env.streams.WorkerDisconnected("wrk_chat")
	event, data := readEvent(t, lines)
	if event != "error" || data != `{"error":"worker_lost"}` {
		t.Errorf("event/data = %s / %s, want error / worker_lost", event, data)
	}
	if len(secondWS.envelopes(t)) != 0 {
		t.Errorf("retry sent %d commands after tokens were shown, want 0", len(secondWS.envelopes(t)))
	}
	waitFor(t, 2*time.Second, "failed task", func() bool {
		task, ok := env.tasks.Task(rt.TaskID)
		return ok && task.Status == "failed"
	})
}

func TestChatBothWorkersDeadEndsWithError(t *testing.T) {
	env := newChatEnv(t)
	secondWS := env.addWorker(t, "wrk_second", "second-host", 50)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	resp, lines, cancel := startChat(t, env, srv.URL)
	defer resp.Body.Close()
	defer cancel()
	readData(t, lines)
	first := waitRunTask(t, env.ws)

	env.streams.Deliver(first.TaskID, StreamEvent{Kind: "error", Error: "first worker dead"})
	second := waitRunTask(t, secondWS)
	readData(t, lines) // retry worker event
	env.streams.Deliver(second.TaskID, StreamEvent{Kind: "error", Error: "second worker dead"})

	event, data := readEvent(t, lines)
	if event != "error" || !strings.Contains(data, "second worker dead") {
		t.Errorf("event/data = %s / %s, want the second worker error", event, data)
	}
	waitFor(t, 2*time.Second, "failed task", func() bool {
		task, ok := env.tasks.Task(first.TaskID)
		return ok && task.Status == "failed"
	})
}

func TestChatReaperTimeoutEndsStream(t *testing.T) {
	env := newChatEnv(t)
	taskID := "tsk_reaper"
	// Fixed reference time + injected clock (ReaperConfig.Now) so the test does
	// not depend on the wall clock; the task is created already past the
	// first-token timeout.
	createdAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := env.tasks.CreateTask(context.Background(), store.Task{
		ID: taskID, Status: "assigned", WorkerID: "wrk_chat",
		CreatedAt: createdAt,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	ts := NewTaskStream(taskID, "wrk_chat")
	env.streams.Add(ts)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go RunReaper(ctx, env.tasks, nil, ReaperConfig{
		Interval:          10 * time.Millisecond,
		FirstTokenTimeout: 50 * time.Millisecond,
		// injected clock: reaper "now" is createdAt + 1 minute (> 50ms timeout)
		Now: func() time.Time { return createdAt.Add(time.Minute) },
		OnTimeout: func(id, reason string) {
			env.streams.FailTask(id, reason)
		},
	})

	var got StreamEvent
	waitFor(t, 3*time.Second, "reaper to end the stream", func() bool {
		select {
		case got = <-ts.Events():
			return true
		default:
			return false
		}
	})
	if got.Kind != "error" || got.Error != "timeout waiting for first token" {
		t.Errorf("event = %+v, want a first-token timeout", got)
	}
	task, ok := env.tasks.Task(taskID)
	if !ok || task.Status != "failed" {
		t.Errorf("task = %+v, want failed", task)
	}
}

func TestChatNextRequestSucceedsAfterWorkerReconnect(t *testing.T) {
	env := newChatEnv(t)
	srv := httptest.NewServer(env.h)
	defer srv.Close()

	firstResp, firstLines, cancelFirst := startChat(t, env, srv.URL)
	readData(t, firstLines)
	firstTask := waitRunTask(t, env.ws)
	env.streams.Deliver(firstTask.TaskID, StreamEvent{Kind: "token", Text: "first answer"})
	env.streams.Deliver(firstTask.TaskID, StreamEvent{Kind: "done"})
	if got := readData(t, firstLines); !strings.Contains(got, "first answer") {
		t.Errorf("first answer = %s", got)
	}
	if got := readData(t, firstLines); got != "[DONE]" {
		t.Errorf("first last frame = %s", got)
	}
	cancelFirst()
	firstResp.Body.Close()

	// Same worker id, fresh socket: the old read loop exits after the
	// replacement is attached.
	reconnected := newFakeWS()
	env.gw.Attach("wrk_chat", reconnected)
	env.streams.WorkerDisconnected("wrk_chat")

	secondResp, secondLines, cancelSecond := startChat(t, env, srv.URL)
	defer secondResp.Body.Close()
	defer cancelSecond()
	readData(t, secondLines)
	secondTask := waitRunTask(t, reconnected)
	if secondTask.TaskID == firstTask.TaskID {
		t.Fatal("second request reused the first task id")
	}
	env.streams.Deliver(secondTask.TaskID, StreamEvent{Kind: "token", Text: "second answer"})
	env.streams.Deliver(secondTask.TaskID, StreamEvent{Kind: "done"})
	if got := readData(t, secondLines); !strings.Contains(got, "second answer") {
		t.Errorf("second answer = %s", got)
	}
	if got := readData(t, secondLines); got != "[DONE]" {
		t.Errorf("second last frame = %s", got)
	}
}

func TestFailRunningTasksOfWorkerLeavesAssignedTasks(t *testing.T) {
	st := store.NewMemoryTaskStore()
	ctx := context.Background()
	_ = st.CreateTask(ctx, store.Task{ID: "running", Status: "running", WorkerID: "wrk_1"})
	_ = st.CreateTask(ctx, store.Task{ID: "assigned", Status: "assigned", WorkerID: "wrk_1"})

	if err := st.FailRunningTasksOfWorker(ctx, "wrk_1", "worker_lost"); err != nil {
		t.Fatalf("FailRunningTasksOfWorker: %v", err)
	}
	running, _ := st.Task("running")
	assigned, _ := st.Task("assigned")
	if running.Status != "failed" || running.Error != "worker_lost" {
		t.Errorf("running task = %+v, want failed", running)
	}
	if assigned.Status != "assigned" {
		t.Errorf("assigned task = %+v, want it left for a retry", assigned)
	}
}
