package crm

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"

	"DarkCS/entity"
	"DarkCS/internal/lib/api/response"
)

// Scheduled manager replies (see docs/crm-message-edit.md). Create and list address the
// chat like send (platform, user_id, ?channel=); edit and cancel address the scheduled
// message by its id and are allowed only to its author (X-Operator-Id) while it is
// pending. Refusals are entity.CrmError codes (renderKnownError).

// ScheduleMessage stores a reply to be sent later.
// Endpoint: POST /api/v1/crm/chats/{platform}/{user_id}/schedule[?channel=]
// Body: {"text", "author_name", "mentions", "reply_to", "send_at": RFC3339}; header
// X-Operator-Id required. Returns 201 with the ScheduledMessage.
func ScheduleMessage(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform, userID := chi.URLParam(r, "platform"), chi.URLParam(r, "user_id")
		var req struct {
			Text       string           `json:"text"`
			AuthorName string           `json:"author_name"`
			Mentions   []entity.Mention `json:"mentions"`
			ReplyTo    string           `json:"reply_to"`
			SendAt     string           `json:"send_at"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("invalid request body"))
			return
		}
		sendAt, err := time.Parse(time.RFC3339, req.SendAt)
		if err != nil {
			renderKnownError(w, r, entity.ErrSendAtInvalid)
			return
		}

		msg, err := handler.ScheduleCrmMessage(platform, userID, chatChannel(r), req.Text, operatorID(r), req.AuthorName, req.Mentions, req.ReplyTo, sendAt)
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to schedule CRM message",
					slog.String("platform", platform),
					slog.String("user_id", userID),
					slog.String("error", err.Error()),
				)
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to schedule message"))
			}
			return
		}
		render.Status(r, http.StatusCreated)
		render.JSON(w, r, response.Ok(msg))
	}
}

// ListScheduled returns the pending scheduled messages of a chat, soonest first.
// Endpoint: GET /api/v1/crm/chats/{platform}/{user_id}/scheduled[?channel=]
func ListScheduled(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform, userID := chi.URLParam(r, "platform"), chi.URLParam(r, "user_id")
		msgs, err := handler.ListScheduledMessages(platform, userID, chatChannel(r))
		if err != nil {
			log.Error("failed to list scheduled messages",
				slog.String("platform", platform),
				slog.String("user_id", userID),
				slog.String("error", err.Error()),
			)
			render.Status(r, http.StatusInternalServerError)
			render.JSON(w, r, response.Error("Failed to list scheduled messages"))
			return
		}
		if msgs == nil {
			msgs = []entity.ScheduledMessage{}
		}
		render.JSON(w, r, response.Ok(msgs))
	}
}

// UpdateScheduled changes a pending scheduled message of the caller.
// Endpoint: PUT /api/v1/crm/scheduled/{id}
// Body: {"text", "send_at": RFC3339, "mentions"}, each optional (absent = unchanged; at
// least one). Returns the updated ScheduledMessage.
func UpdateScheduled(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var req struct {
			Text     *string          `json:"text"`
			SendAt   *string          `json:"send_at"`
			Mentions []entity.Mention `json:"mentions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Text == nil && req.SendAt == nil && req.Mentions == nil) {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("text, send_at or mentions is required"))
			return
		}
		var sendAt *time.Time
		if req.SendAt != nil {
			t, err := time.Parse(time.RFC3339, *req.SendAt)
			if err != nil {
				renderKnownError(w, r, entity.ErrSendAtInvalid)
				return
			}
			sendAt = &t
		}

		msg, err := handler.UpdateScheduledMessage(id, operatorID(r), req.Text, req.Mentions, sendAt)
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to update scheduled message", slog.String("id", id), slog.String("error", err.Error()))
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to update scheduled message"))
			}
			return
		}
		render.JSON(w, r, response.Ok(msg))
	}
}

// CancelScheduled cancels a pending scheduled message of the caller (kept as canceled).
// Endpoint: DELETE /api/v1/crm/scheduled/{id}. Returns the canceled ScheduledMessage.
func CancelScheduled(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		msg, err := handler.CancelScheduledMessage(id, operatorID(r))
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to cancel scheduled message", slog.String("id", id), slog.String("error", err.Error()))
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to cancel scheduled message"))
			}
			return
		}
		render.JSON(w, r, response.Ok(msg))
	}
}
