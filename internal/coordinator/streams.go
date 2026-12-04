package coordinator

import (
	"sync"

	"node-agent/internal/api"
)

// StreamEvent is one message relayed from a worker to the chat stream waiting
// on that task. Kind is one of "started", "token", "done" or "error".
type StreamEvent struct {
	Kind             string
	Text             string
	Error            string
	PromptTokens     int
	CompletionTokens int
}

// TaskStream is the inbox for one HTTP streaming request. The WebSocket read
// loop pushes events; the chat handler consumes them and flushes SSE frames.
type TaskStream struct {
	TaskID   string
	WorkerID string

	events chan StreamEvent
	done   chan struct{}
	once   sync.Once
}

func NewTaskStream(taskID, workerID string) *TaskStream {
	return &TaskStream{
		TaskID:   taskID,
		WorkerID: workerID,
		events:   make(chan StreamEvent, 256),
		done:     make(chan struct{}),
	}
}

// Send delivers ev without ever blocking the WebSocket read loop. A slow or
// finished stream drops the event; the stream's own timeout ends the request.
func (t *TaskStream) Send(ev StreamEvent) bool {
	select {
	case <-t.done:
		return false
	case t.events <- ev:
		return true
	default:
		return false
	}
}

func (t *TaskStream) Events() <-chan StreamEvent { return t.events }

// Close releases any goroutine waiting for the stream.
func (t *TaskStream) Close() {
	t.once.Do(func() { close(t.done) })
}

// TaskStreams routes worker messages to the right in-flight chat request.
// There is at most one stream per task and per worker.
type TaskStreams struct {
	mu       sync.Mutex
	byTask   map[string]*TaskStream
	byWorker map[string]string
}

func NewTaskStreams() *TaskStreams {
	return &TaskStreams{
		byTask:   make(map[string]*TaskStream),
		byWorker: make(map[string]string),
	}
}

func (m *TaskStreams) Add(ts *TaskStream) {
	m.mu.Lock()
	if prev := m.byTask[ts.TaskID]; prev != nil {
		delete(m.byWorker, prev.WorkerID)
	}
	m.byTask[ts.TaskID] = ts
	m.byWorker[ts.WorkerID] = ts.TaskID
	m.mu.Unlock()
}

// Remove unregisters a finished stream. It does not close the stream, so an
// event already queued by the worker can still be read by the handler.
func (m *TaskStreams) Remove(taskID string) {
	m.mu.Lock()
	if ts := m.byTask[taskID]; ts != nil {
		delete(m.byWorker, ts.WorkerID)
	}
	delete(m.byTask, taskID)
	m.mu.Unlock()
}

// TaskIDForWorker returns the task currently assigned to a worker. Task
// messages from the agent carry a task id, but checking the mapping also stops
// a stale worker from injecting events into another worker's stream.
func (m *TaskStreams) TaskIDForWorker(workerID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byWorker[workerID]
	return id, ok
}

func (m *TaskStreams) Get(taskID string) (*TaskStream, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ts, ok := m.byTask[taskID]
	return ts, ok
}

// Deliver routes a message from a worker to its task's stream.
func (m *TaskStreams) Deliver(taskID string, ev StreamEvent) bool {
	ts, ok := m.Get(taskID)
	if !ok {
		return false
	}
	return ts.Send(ev)
}

// WorkerDisconnected ends the active stream for workerID immediately. The
// reaper would also catch the task later, but the HTTP client should not wait
// for an offline timeout to learn that the worker is gone.
func (m *TaskStreams) WorkerDisconnected(workerID string) bool {
	m.mu.Lock()
	taskID := m.byWorker[workerID]
	ts := m.byTask[taskID]
	if taskID != "" {
		delete(m.byWorker, workerID)
		delete(m.byTask, taskID)
	}
	m.mu.Unlock()

	if ts == nil {
		return false
	}
	return ts.Send(StreamEvent{Kind: "error", Error: "worker_lost"})
}

// FailTask ends a specific stream with a readable error, used by the reaper.
func (m *TaskStreams) FailTask(taskID, reason string) bool {
	ts, ok := m.Get(taskID)
	if !ok {
		return false
	}
	m.Remove(taskID)
	return ts.Send(StreamEvent{Kind: "error", Error: reason})
}

// EnvelopeFor converts a worker's command message into a stream event. It
// returns false for message types that are not task progress reports.
func EnvelopeFor(taskID string, env api.Envelope) (StreamEvent, bool) {
	switch env.Type {
	case api.MessageTaskStarted:
		if env.TaskStarted == nil || env.TaskStarted.TaskID != taskID {
			return StreamEvent{}, false
		}
		return StreamEvent{Kind: "started"}, true
	case api.MessageToken:
		if env.Token == nil || env.Token.TaskID != taskID {
			return StreamEvent{}, false
		}
		return StreamEvent{Kind: "token", Text: env.Token.Text}, true
	case api.MessageTaskDone:
		if env.TaskDone == nil || env.TaskDone.TaskID != taskID {
			return StreamEvent{}, false
		}
		return StreamEvent{
			Kind:             "done",
			PromptTokens:     env.TaskDone.PromptTokens,
			CompletionTokens: env.TaskDone.CompletionTokens,
		}, true
	case api.MessageTaskError:
		if env.TaskError == nil || env.TaskError.TaskID != taskID {
			return StreamEvent{}, false
		}
		return StreamEvent{Kind: "error", Error: env.TaskError.Error}, true
	}
	return StreamEvent{}, false
}
