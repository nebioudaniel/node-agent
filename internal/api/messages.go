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

	// Agent -> coordinator.
	MessageModelState = "model_state"
	MessagePong       = "pong"
	MessageGoingAway  = "going_away"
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
