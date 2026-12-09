package crm

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"

	"DarkCS/internal/lib/api/response"
)

// ReactToMessage sets or removes our reaction on an incoming message of a Telegram bot or
// group chat; business chats are refused with 409 reaction_business_unavailable.
// Endpoint: POST /api/v1/crm/chats/{platform}/{user_id}/messages/{id}/reaction[?channel=]
// Body: {"emoji": "👍", "author_name": "Олена"}; emoji "" removes the reaction,
// author_name is optional. Returns the updated message (reactions).
func ReactToMessage(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform, userID, messageID := chi.URLParam(r, "platform"), chi.URLParam(r, "user_id"), chi.URLParam(r, "id")
		var req struct {
			Emoji      *string `json:"emoji"`
			AuthorName string  `json:"author_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Emoji == nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("emoji is required (\"\" removes the reaction)"))
			return
		}

		msg, err := handler.ReactToCrmMessage(platform, userID, chatChannel(r), messageID, *req.Emoji, operatorID(r), req.AuthorName)
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to set reaction",
					slog.String("platform", platform),
					slog.String("user_id", userID),
					slog.String("message_id", messageID),
					slog.String("error", err.Error()),
				)
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to set reaction"))
			}
			return
		}
		render.JSON(w, r, response.Ok(msg))
	}
}
