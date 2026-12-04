package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"node-agent/internal/agent/runtime"
	"node-agent/internal/api"
)

// runTask streams a chat completion from llama-server and relays every token
// to the coordinator over the command WebSocket. Message content is never
// logged; only task ids and error reasons are.
func (h *CommandHandler) handleRunTask(parent context.Context, msg api.RunTask) {
	if h.supervisor == nil || h.supervisor.State() != runtime.StateReady || h.supervisor.BaseURL() == "" {
		h.log.Warn("run_task rejected; no model is ready", "task", msg.TaskID, "model", msg.Model)
		h.replyTaskError(msg.TaskID, "no model is ready on this worker")
		return
	}

	ctx, cancel := context.WithCancel(parent)
	h.taskMu.Lock()
	h.taskCancels[msg.TaskID] = cancel
	h.taskMu.Unlock()

	go func() {
		defer func() {
			h.taskMu.Lock()
			delete(h.taskCancels, msg.TaskID)
			h.taskMu.Unlock()
			cancel()
		}()
		h.runTask(ctx, msg)
	}()
}

func (h *CommandHandler) runTask(ctx context.Context, msg api.RunTask) {
	base := strings.TrimRight(h.supervisor.BaseURL(), "/")
	body, err := json.Marshal(map[string]any{
		"model":      msg.Model,
		"messages":   msg.Messages,
		"max_tokens": msg.MaxTokens,
		"stream":     true,
	})
	if err != nil {
		h.replyTaskError(msg.TaskID, "encode request failed")
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		h.replyTaskError(msg.TaskID, "build request failed")
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			h.replyTaskError(msg.TaskID, "cancelled")
			return
		}
		h.log.Warn("llama-server request failed", "task", msg.TaskID, "err", err)
		h.replyTaskError(msg.TaskID, "llama-server request failed")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		h.replyTaskError(msg.TaskID, "llama-server returned "+resp.Status)
		return
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	started := false
	tokens := 0

	for scanner.Scan() {
		text, done, err := parseSSELine(scanner.Text())
		if err != nil {
			h.log.Warn("invalid llama-server SSE line", "task", msg.TaskID, "err", err)
			h.replyTaskError(msg.TaskID, "invalid llama-server response")
			return
		}
		if done {
			break
		}
		if text == "" {
			continue
		}
		if !started {
			started = true
			h.reply(api.Envelope{
				Type:        api.MessageTaskStarted,
				TaskStarted: &api.TaskStarted{TaskID: msg.TaskID},
			})
		}
		h.reply(api.Envelope{
			Type:  api.MessageToken,
			Token: &api.Token{TaskID: msg.TaskID, Text: text},
		})
		tokens++
	}

	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			h.replyTaskError(msg.TaskID, "cancelled")
			return
		}
		h.log.Warn("llama-server stream failed", "task", msg.TaskID, "err", err)
		h.replyTaskError(msg.TaskID, "llama-server stream failed")
		return
	}
	if !started {
		h.replyTaskError(msg.TaskID, "llama-server produced no tokens")
		return
	}

	h.reply(api.Envelope{
		Type: api.MessageTaskDone,
		TaskDone: &api.TaskDone{
			TaskID:           msg.TaskID,
			PromptTokens:     estimatePromptTokens(msg.Messages),
			CompletionTokens: tokens,
		},
	})
}

func (h *CommandHandler) cancelTask(taskID string) {
	h.taskMu.Lock()
	cancel := h.taskCancels[taskID]
	h.taskMu.Unlock()
	if cancel == nil {
		return
	}
	h.log.Info("cancelling task", "task", taskID)
	cancel()
	h.replyTaskError(taskID, "cancelled")
}

func (h *CommandHandler) replyTaskError(taskID, reason string) {
	h.reply(api.Envelope{
		Type:      api.MessageTaskError,
		TaskError: &api.TaskError{TaskID: taskID, Error: reason},
	})
}

func idOf(msg *api.RunTask) string {
	if msg == nil {
		return ""
	}
	return msg.TaskID
}

// estimatePromptTokens is a cheap approximation used only for task accounting.
// A real tokenizer is deliberately not pulled in for this step.
func estimatePromptTokens(messages []any) int {
	b, err := json.Marshal(messages)
	if err != nil {
		return 1
	}
	n := len(b) / 4
	if n < 1 {
		return 1
	}
	return n
}
