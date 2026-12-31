package mcpcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/UFFeScience/akoflow/internal/mcpbridge"
)

// ChatProvider binds the same account for MCP selection and the final answer.
type ChatProvider interface {
	BindConversation(context.Context, string, string) (
		func(context.Context, string, string) (string, error),
		func(context.Context, string, string, func(string) error) error, func() error, error)
}

type chatState struct {
	ctx       context.Context
	cancel    context.CancelFunc
	pending   map[string]pendingCall
	active    int
	historyMu sync.Mutex
}

type chatRequest struct {
	DeclineID  string        `json:"declineId,omitempty"`
	InstanceID string        `json:"instanceId,omitempty"`
	Messages   []chatMessage `json:"messages"`
	Path       string        `json:"path"`
	Provider   string        `json:"provider"`
	Model      string        `json:"model"`
	ApprovalID string        `json:"approvalId,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type pendingCall struct {
	request [32]byte
	expires time.Time
	call    chatCall
}

type chatCall struct {
	check     func() error
	Name      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
}

type chatEvent map[string]any
type turn struct {
	check      func() error
	request    chatRequest
	send       func(chatEvent) error
	decide     func(context.Context, string, string) (string, error)
	answer     func(context.Context, string, string, func(string) error) error
	results    []chatEvent
	operations []mcpbridge.Operation
}

func (m *Manager) resetChatLocked() {
	if m.chat.cancel != nil {
		m.chat.cancel()
	}
	m.chat.ctx, m.chat.cancel = nil, nil
	m.chat.pending = nil
}

func chatDecode(w http.ResponseWriter, r *http.Request, limit int64, value any) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		fail(w, 415, "Content-Type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if dec.Decode(value) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "Invalid or oversized chat request")
		return false
	}
	return true
}

func safeMessages(messages []chatMessage, token string) bool {
	for _, msg := range messages {
		data, _ := json.Marshal(msg.Content)
		clean, err := mcpbridge.RedactJSON(data, token)
		if err != nil || string(data) != string(clean) {
			return false
		}
	}
	return true
}

func (r chatRequest) valid() bool {
	if len(r.Messages) < 1 || len(r.Messages) > 24 || r.Messages[len(r.Messages)-1].Role != "user" {
		return false
	}
	if r.Provider == "" || r.Model == "" || len(r.Provider) > 64 || len(r.Model) > 256 || len(r.ApprovalID) > 64 {
		return false
	}
	if len(r.Path) > 1024 || !strings.HasPrefix(r.Path, "/") || strings.ContainsAny(r.Path, "?#\r\n") {
		return false
	}
	for _, msg := range r.Messages {
		if (msg.Role != "user" && msg.Role != "assistant") || strings.TrimSpace(msg.Content) == "" || utf8.RuneCountInString(msg.Content) > 12000 {
			return false
		}
	}
	return true
}

func (r chatRequest) fingerprint() [32]byte {
	r.ApprovalID = ""
	data, _ := json.Marshal(r)
	return sha256.Sum256(data)
}

func (m *Manager) startChat(ctx context.Context, req chatRequest) (context.Context, func(), *chatCall, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.chat.active >= 4 {
		return nil, nil, nil, false, errors.New("Chat is busy. Try again shortly.")
	}
	var approved *chatCall
	if id := req.ApprovalID; id != "" {
		saved, ok := m.chat.pending[id]
		if !ok || !m.enabled || time.Now().After(saved.expires) || saved.request != req.fingerprint() {
			return nil, nil, nil, false, errors.New("Approval expired or changed. Ask for a new proposal.")
		}
		delete(m.chat.pending, id)
		approved = &saved.call
	}
	if m.chat.ctx == nil {
		m.chat.ctx, m.chat.cancel = context.WithCancel(context.Background())
	}
	m.chat.active++
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	stop := context.AfterFunc(m.chat.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
		m.mu.Lock()
		m.chat.active--
		m.mu.Unlock()
	}, approved, m.enabled, nil
}

func (m *Manager) review(ctx context.Context, t *turn, call chatCall) error {
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if !m.enabled || m.closed {
		m.mu.Unlock()
		return errors.New("MCP disconnected")
	}
	if m.chat.pending == nil {
		m.chat.pending = map[string]pendingCall{}
	}
	for id, old := range m.chat.pending {
		if time.Now().After(old.expires) {
			delete(m.chat.pending, id)
		}
	}
	if len(m.chat.pending) >= 64 {
		m.mu.Unlock()
		return errors.New("Too many pending approvals. Try again in five minutes.")
	}
	id := randomValue(24)
	call.check = t.check
	m.chat.pending[id] = pendingCall{request: t.request.fingerprint(), expires: time.Now().Add(5 * time.Minute), call: call}
	m.mu.Unlock()
	if err := t.status("Awaiting approval · " + call.Name); err != nil {
		return err
	}
	return t.send(chatEvent{"type": "approval", "id": id, "name": call.Name, "arguments": call.Arguments})
}

func (m *Manager) chatTurn(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if !chatDecode(w, r, 512<<10, &req) {
		return
	}
	if req.DeclineID != "" {
		m.mu.Lock()
		delete(m.chat.pending, req.DeclineID)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(chatEvent{"type": "done"})
		_ = http.NewResponseController(w).Flush()
		return
	}
	if !req.valid() {
		fail(w, 422, "Choose a connected model and send up to 24 chat messages.")
		return
	}
	if m.options.ChatInstance != nil && !m.options.ChatInstance(r.Context(), req.InstanceID) {
		fail(w, 409, "The active instance has changed. Reload before continuing.")
		return
	}
	if !safeMessages(req.Messages, m.options.APIToken) {
		fail(w, 422, "Remove credentials from the message and use MCP & AI apps to connect.")
		return
	}
	ctx, finish, approved, enabled, err := m.startChat(r.Context(), req)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	defer finish()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	encoder := json.NewEncoder(w)
	t := &turn{request: req, send: func(event chatEvent) error {
		if err := encoder.Encode(event); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}}
	if err := t.status("Connecting to " + req.Provider + " · " + req.Model); err != nil {
		return
	}
	t.decide, t.answer, t.check, err = m.options.Chat.BindConversation(ctx, req.Provider, req.Model)
	if err == nil && approved != nil {
		err = approved.check()
	}
	if err == nil {
		err = m.runChat(ctx, t, approved, enabled)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("The chat was stopped, timed out or MCP settings changed.")
		}
		_ = t.send(chatEvent{"type": "error", "message": err.Error()})
		return
	}
	_ = t.send(chatEvent{"type": "done"})
}

func (t *turn) status(message string) error {
	return t.send(chatEvent{"type": "status", "message": message})
}
