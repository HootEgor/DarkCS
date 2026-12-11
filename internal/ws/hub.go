package ws

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"DarkCS/entity"
)

// ClientMessageHandler handles incoming WebSocket messages from CRM clients.
type ClientMessageHandler interface {
	HandleMarkRead(username, platform, userID, channel string) error
}

// Event represents a WebSocket event sent to CRM clients.
type Event struct {
	Type string      `json:"type"` // "new_message", "message_edited", "message_deleted", "messages_deleted", "typing", "read_receipt", "history_imported", "group_updated", "scheduled_created", "scheduled_updated", "scheduled_deleted", "message_reaction"
	Data interface{} `json:"data"`
}

// Hub maintains the set of active WebSocket clients and broadcasts events.
type Hub struct {
	clients    map[*Client]bool
	broadcast  chan *Event
	register   chan *Client
	unregister chan *Client
	mu         sync.RWMutex
	handler    ClientMessageHandler
	log        *slog.Logger
}

// NewHub creates a new Hub instance.
func NewHub(log *slog.Logger) *Hub {
	return &Hub{
		clients:    make(map[*Client]bool),
		broadcast:  make(chan *Event, 256),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		log:        log,
	}
}

// SetHandler sets the handler for incoming client messages.
func (h *Hub) SetHandler(handler ClientMessageHandler) {
	h.handler = handler
}

// Run starts the hub's event loop. Should be called in a goroutine.
func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			h.clients[client] = true
			h.mu.Unlock()

		case client := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[client]; ok {
				delete(h.clients, client)
				close(client.send)
			}
			h.mu.Unlock()

		case event := <-h.broadcast:
			data, err := json.Marshal(event)
			if err != nil {
				continue
			}
			h.mu.RLock()
			for client := range h.clients {
				select {
				case client.send <- data:
				default:
					close(client.send)
					delete(h.clients, client)
				}
			}
			h.mu.RUnlock()
		}
	}
}

// BroadcastMessage sends a new_message event to all connected CRM clients.
func (h *Hub) BroadcastMessage(msg entity.ChatMessage) {
	h.broadcast <- &Event{
		Type: "new_message",
		Data: msg,
	}
}

// BroadcastTyping sends a typing event to all connected CRM clients.
func (h *Hub) BroadcastTyping(platform, userID string) {
	h.broadcast <- &Event{
		Type: "typing",
		Data: map[string]string{
			"platform": platform,
			"user_id":  userID,
		},
	}
}

// BroadcastReadReceipt sends a read_receipt event to all connected CRM clients.
// channel is omitted for chats without one (everything except Telegram Business).
func (h *Hub) BroadcastReadReceipt(username, platform, userID, channel string) {
	data := map[string]string{
		"username": username,
		"platform": platform,
		"user_id":  userID,
	}
	if channel != "" {
		data["channel"] = channel
	}
	h.broadcast <- &Event{
		Type: "read_receipt",
		Data: data,
	}
}

// BroadcastMessageDeleted sends a message_deleted event with the full message as stored
// after a deletion (deleted_at set, text kept), whether a manager deleted it through the
// CRM or it was deleted in a Telegram Business chat.
func (h *Hub) BroadcastMessageDeleted(msg entity.ChatMessage) {
	h.broadcast <- &Event{
		Type: "message_deleted",
		Data: msg,
	}
}

// BroadcastMessageEdited sends the updated message after an edit, made in Telegram or by a
// manager through the CRM.
func (h *Hub) BroadcastMessageEdited(msg entity.ChatMessage) {
	h.broadcast <- &Event{
		Type: "message_edited",
		Data: msg,
	}
}

// BroadcastMessagesDeleted reports messages deleted in Telegram (they stay stored, marked
// deleted). ids are the CRM message ids, tgMessageIDs the matching Telegram ids. Kept for
// existing clients; each message is also sent as message_deleted.
func (h *Hub) BroadcastMessagesDeleted(platform, userID, channel string, ids []string, tgMessageIDs []int64, deletedAt time.Time) {
	h.broadcast <- &Event{
		Type: "messages_deleted",
		Data: map[string]any{
			"platform":       platform,
			"user_id":        userID,
			"channel":        channel,
			"ids":            ids,
			"tg_message_ids": tgMessageIDs,
			"deleted_at":     deletedAt,
		},
	}
}

// BroadcastHistoryImported tells CRM clients to reload a chat whose older history was imported.
func (h *Hub) BroadcastHistoryImported(platform, userID, channel string, count int) {
	h.broadcast <- &Event{
		Type: "history_imported",
		Data: map[string]any{
			"platform": platform,
			"user_id":  userID,
			"channel":  channel,
			"count":    count,
		},
	}
}

// BroadcastGroupUpdated tells CRM clients a Telegram group was added, approved, rejected
// or left, so pending groups can be shown for review.
func (h *Hub) BroadcastGroupUpdated(group entity.TelegramGroup) {
	h.broadcast <- &Event{
		Type: "group_updated",
		Data: group,
	}
}

// clientEvent represents an incoming WebSocket message from a CRM client.
type clientEvent struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// HandleClientMessage parses and dispatches an incoming message from a client.
func (h *Hub) HandleClientMessage(username string, raw []byte) {
	if h.handler == nil {
		return
	}

	var event clientEvent
	if err := json.Unmarshal(raw, &event); err != nil {
		if h.log != nil {
			h.log.Warn("failed to parse client ws message", slog.String("error", err.Error()))
		}
		return
	}

	switch event.Type {
	case "mark_read":
		var data struct {
			Platform string `json:"platform"`
			UserID   string `json:"user_id"`
			Channel  string `json:"channel"` // optional; Telegram Business chats only
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			if h.log != nil {
				h.log.Warn("failed to parse mark_read data", slog.String("error", err.Error()))
			}
			return
		}
		if data.Platform == "" || data.UserID == "" {
			return
		}
		if err := h.handler.HandleMarkRead(username, data.Platform, data.UserID, data.Channel); err != nil {
			if h.log != nil {
				h.log.Error("failed to handle mark_read",
					slog.String("username", username),
					slog.String("platform", data.Platform),
					slog.String("user_id", data.UserID),
					slog.String("error", err.Error()),
				)
			}
		}
	}
}

// Scheduled message events: the payload is the ScheduledMessage as stored.
// scheduled_created / scheduled_updated (edited, or failed with status "failed" and
// error) / scheduled_deleted (canceled, or sent: the new_message of the chat message
// comes first).
const (
	EventScheduledCreated = "scheduled_created"
	EventScheduledUpdated = "scheduled_updated"
	EventScheduledDeleted = "scheduled_deleted"
)

// BroadcastScheduled sends a scheduled message event (EventScheduled*) to all connected CRM clients.
func (h *Hub) BroadcastScheduled(eventType string, msg entity.ScheduledMessage) {
	h.broadcast <- &Event{
		Type: eventType,
		Data: msg,
	}
}

// BroadcastMessageReaction sends the message after a reaction on it changed: ours set or
// removed through the CRM (reactions), or a chat participant's mirrored from Telegram
// (participant_reactions, reaction_counts).
func (h *Hub) BroadcastMessageReaction(msg entity.ChatMessage) {
	h.broadcast <- &Event{
		Type: "message_reaction",
		Data: msg,
	}
}
