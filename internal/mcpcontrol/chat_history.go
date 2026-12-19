package mcpcontrol

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/UFFeScience/akoflow/internal/mcpbridge"
)

type transcript struct {
	ID       string              `json:"id"`
	Title    string              `json:"title"`
	Provider string              `json:"provider"`
	Model    string              `json:"model"`
	Messages []transcriptMessage `json:"messages"`
}

type transcriptMessage struct {
	chatMessage
	Path     string      `json:"path,omitempty"`
	Provider string      `json:"provider,omitempty"`
	Model    string      `json:"model,omitempty"`
	Events   []chatEvent `json:"events,omitempty"`
}

type chatArchive struct {
	Revision string       `json:"revision"`
	Sessions []transcript `json:"sessions"`
}

func (a chatArchive) valid() bool {
	if a.Sessions == nil || len(a.Sessions) > 60 {
		return false
	}
	seen := map[string]bool{}
	for _, session := range a.Sessions {
		if session.ID == "" || len(session.ID) > 128 || seen[session.ID] || len(session.Messages) > 200 || len(session.Title) > 1024 {
			return false
		}
		seen[session.ID] = true
		for _, msg := range session.Messages {
			if msg.Role != "user" && msg.Role != "assistant" {
				return false
			}
			for _, ev := range msg.Events {
				switch ev["type"] {
				case "result", "tool", "status":
				default:
					return false
				}
			}
		}
	}
	return true
}

// Keep conversation records off browser storage and outside exported workflow data.
// Only the Desktop control API has access. Each write replaces one instance's
// snapshot atomically and must match the version the window actually read.
func (m *Manager) chatHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("instance")
	if len(id) > 256 || id == "" {
		fail(w, 400, "Invalid instance")
		return
	}
	if m.options.ChatInstance != nil && !m.options.ChatInstance(r.Context(), id) {
		fail(w, 409, "Chat history belongs to another instance")
		return
	}
	file := filepath.Join(m.options.Directory, "chats", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
	var update chatArchive
	if r.Method == "PUT" {
		if !chatDecode(w, r, 16<<20, &update) {
			return
		}
		if !update.valid() {
			fail(w, 422, "Invalid sessions, messages or chat events")
			return
		}
	}
	m.chat.historyMu.Lock()
	defer m.chat.historyMu.Unlock()
	current := chatArchive{Revision: "empty", Sessions: []transcript{}}
	data, err := os.ReadFile(file)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || json.Unmarshal(data, &current) != nil || !current.valid()) {
		fail(w, 500, "Could not read the chat history")
		return
	}
	if r.Method == "GET" {
		writeJSON(w, 200, current)
		return
	}
	if current.Revision != update.Revision {
		fail(w, 409, "Another window changed this history. Reload before saving.")
		return
	}
	update.Revision = randomValue(16)
	data, err = json.Marshal(update)
	if err != nil {
		fail(w, 400, "Invalid chat history")
		return
	}
	data, err = mcpbridge.RedactJSON(data, m.options.APIToken)
	if err != nil || privateWrite(file, data) != nil {
		fail(w, 500, "Could not save the chat history")
		return
	}
	writeJSON(w, 200, map[string]string{"revision": update.Revision})
}
