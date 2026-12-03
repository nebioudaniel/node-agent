package api

// Message types carried by the worker command WebSocket. The set is closed:
// the agent has a fixed switch and ignores anything it does not recognise.
// There is deliberately no "exec" type: the coordinator can only ask an agent
// to manage models, never to run arbitrary commands.
const (
	// Coordinator -> agent.
	MessageLoadModel   = "load_model"
	MessageUnloadModel = "unload_model"
	MessagePing        = "ping"
	MessageDrain       = "drain"
	MessageRunTask     = "run_task"
	MessageCancelTask  = "cancel_task"

	// Agent -> coordinator.
	MessageModelState = "model_state"
	MessagePong       = "pong"
	MessageGoingAway  = "going_away"
	MessageTaskStarted = "task_started"
	MessageToken       = "token"
	MessageTaskDone    = "task_done"
	MessageTaskError   = "task_error"
)

// Model lifecycle states reported by the agent.
const (
	ModelStateLoading  = "loading"
	ModelStateReady    = "ready"
	ModelStateFailed   = "failed"
	ModelStateUnloaded = "unloaded"
)

// Envelope is the single message shape used in both directions. Type selects
// which payload field, if any, is meaningful. Keeping one envelope makes the
// wire format easy to log and to extend without a second framing layer.
type Envelope struct {
	Type        string       `json:"type"`
	LoadModel   *LoadModel   `json:"load_model,omitempty"`
	UnloadModel *UnloadModel `json:"unload_model,omitempty"`
	ModelState  *ModelState  `json:"model_state,omitempty"`
	RunTask     *RunTask     `json:"run_task,omitempty"`
	CancelTask  *CancelTask  `json:"cancel_task,omitempty"`
	TaskStarted *TaskStarted `json:"task_started,omitempty"`
	Token       *Token       `json:"token,omitempty"`
	TaskDone    *TaskDone    `json:"task_done,omitempty"`
	TaskError   *TaskError   `json:"task_error,omitempty"`
}

type RunTask struct {
	TaskID    string `json:"task_id"`
	Model     string `json:"model"`
	Messages  []any  `json:"messages"`
	MaxTokens int    `json:"max_tokens"`
}

type CancelTask struct {
	TaskID string `json:"task_id"`
}

type TaskStarted struct {
	TaskID string `json:"task_id"`
}

type Token struct {
	TaskID string `json:"task_id"`
	Text   string `json:"text"`
}

type TaskDone struct {
	TaskID           string `json:"task_id"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
}

type TaskError struct {
	TaskID string `json:"task_id"`
	Error  string `json:"error"`
}

// LoadModel tells an agent to download, verify, and serve one model.
type LoadModel struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// UnloadModel tells an agent to stop serving one model.
type UnloadModel struct {
	Name string `json:"name"`
}

// ModelState is the agent's progress report for a model. Error is set only
// when State is "failed".
type ModelState struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}
