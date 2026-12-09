package crm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/entity"
	"DarkCS/internal/lib/api/cont"
	"DarkCS/internal/lib/api/response"
)

// Core defines the methods required by CRM handlers.
type Core interface {
	GetActiveChats(username string) ([]entity.ChatSummary, error)
	GetChatMessages(platform, userID, channel string, limit, offset int) ([]entity.ChatMessage, error)
	ListMessagesSince(ctx context.Context, since time.Time, afterID primitive.ObjectID, platforms []string, limit int) ([]entity.ChatMessage, error)
	SendCrmMessage(platform, userID, channel, text, operatorID, authorName string, mentions []entity.Mention, replyTo string) (*entity.ChatMessage, error)
	EditCrmMessage(platform, userID, channel, messageID, text, operatorID string, mentions []entity.Mention) (*entity.ChatMessage, error)
	DeleteCrmMessage(platform, userID, channel, messageID, operatorID string) (*entity.ChatMessage, error)
	DownloadFile(fileID primitive.ObjectID) (filename, mimeType string, reader io.ReadCloser, err error)
	UploadFile(filename string, reader io.Reader, meta entity.FileMetadata) (primitive.ObjectID, int64, error)
	SendCrmFiles(platform, userID, channel, caption, operatorID, authorName string, attachments []entity.Attachment, replyTo string) (*entity.ChatMessage, error)
	ScheduleCrmMessage(platform, userID, channel, text, operatorID, authorName string, mentions []entity.Mention, replyTo string, sendAt time.Time) (*entity.ScheduledMessage, error)
	ListScheduledMessages(platform, userID, channel string) ([]entity.ScheduledMessage, error)
	UpdateScheduledMessage(id, operatorID string, text *string, mentions []entity.Mention, sendAt *time.Time) (*entity.ScheduledMessage, error)
	CancelScheduledMessage(id, operatorID string) (*entity.ScheduledMessage, error)
	ReactToCrmMessage(platform, userID, channel, messageID, emoji, operatorID, authorName string) (*entity.ChatMessage, error)
	FileSigningSecret() string
	IssueWsTicket(username string) (string, error)
	ListBusinessAccounts() ([]entity.BusinessConnection, error)
	GetHistoryStatus(platform, userID, channel string) (*entity.ChatHistoryStatus, error)
	ImportChatHistory(username, platform, userID, channel string, r io.Reader) (*entity.ChatHistoryImportResult, error)
	ListTelegramGroups(status string) ([]entity.TelegramGroup, error)
	ApproveGroup(chatID int64, username string) (*entity.TelegramGroup, error)
	RejectGroup(chatID int64, username string) (*entity.TelegramGroup, error)
	ListGroupTopics(chatID int64) ([]entity.TelegramGroupTopic, error)
	RenameGroupTopic(chatID, threadID int64, name string) error
	ListGroupMembers(chatID int64, includeLeft bool) (*entity.TelegramGroupMembers, error)
	GetGroupMember(chatID, userID int64) (*entity.TelegramGroupMember, error)
}

// chatChannel reads the optional ?channel= query that, with platform and user_id,
// identifies a chat. Only Telegram Business chats (the premium account owner id) and
// group chats (the forum topic id) have one; clients that never send it keep addressing
// the default channel.
func chatChannel(r *http.Request) string {
	return r.URL.Query().Get("channel")
}

// Operator identity sent by the CRM on replies. The header is optional (older clients
// and integrations send none); a value that is too long or has characters outside the
// allowed set is dropped rather than rejected, so a bad header never blocks a send.
const (
	operatorIDHeader = "X-Operator-Id"
	maxOperatorIDLen = 64
)

var operatorIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// operatorID returns the validated X-Operator-Id header value, or "" when absent or invalid.
func operatorID(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get(operatorIDHeader))
	if v == "" || len(v) > maxOperatorIDLen || !operatorIDPattern.MatchString(v) {
		return ""
	}
	return v
}

// Incremental listing limits (GET /crm/messages).
const (
	defaultSinceLimit = 200
	maxSinceLimit     = 500
)

// messagesSincePage is the data of GET /crm/messages: a page of changed messages and the
// cursor to continue from. Next is nil when the page is empty.
type messagesSincePage struct {
	Messages []entity.ChatMessage `json:"messages"`
	Next     *messagesCursor      `json:"next"`
	HasMore  bool                 `json:"has_more"`
}

// messagesCursor is passed back as ?since=&after_id= to continue after the last row of a
// page. Since is RFC3339 with fractional seconds: Mongo stores milliseconds, and a
// cursor rounded to whole seconds would re-read the last second's rows every pull.
type messagesCursor struct {
	Since   string `json:"since"`
	AfterID string `json:"after_id"`
}

// ListMessages returns messages changed since a cursor, across all chats, for external
// consumers that mirror the message store incrementally (edits and soft deletes included).
// Endpoint: GET /api/v1/crm/messages?since=RFC3339[&after_id=hex][&limit=200][&platforms=a,b]
func ListMessages(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()

		sinceRaw := q.Get("since")
		if sinceRaw == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("since is required (RFC3339)"))
			return
		}
		since, err := time.Parse(time.RFC3339Nano, sinceRaw)
		if err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("since must be an RFC3339 time"))
			return
		}

		var afterID primitive.ObjectID
		if raw := q.Get("after_id"); raw != "" {
			afterID, err = primitive.ObjectIDFromHex(raw)
			if err != nil {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, response.Error("after_id must be a hex ObjectID"))
				return
			}
		}

		limit := defaultSinceLimit
		if l := q.Get("limit"); l != "" {
			v, err := strconv.Atoi(l)
			if err != nil || v <= 0 {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, response.Error("limit must be a positive integer"))
				return
			}
			limit = min(v, maxSinceLimit)
		}

		var platforms []string
		for _, p := range strings.Split(q.Get("platforms"), ",") {
			if p = strings.TrimSpace(p); p != "" {
				platforms = append(platforms, p)
			}
		}

		messages, err := handler.ListMessagesSince(r.Context(), since, afterID, platforms, limit)
		if err != nil {
			log.Error("failed to list messages since",
				slog.String("since", sinceRaw),
				slog.String("after_id", afterID.Hex()),
				slog.String("error", err.Error()),
			)
			render.Status(r, http.StatusInternalServerError)
			render.JSON(w, r, response.Error("Failed to list messages"))
			return
		}

		page := messagesSincePage{Messages: messages, HasMore: len(messages) == limit}
		if page.Messages == nil {
			page.Messages = []entity.ChatMessage{}
		}
		if n := len(messages); n > 0 {
			last := messages[n-1]
			page.Next = &messagesCursor{
				Since:   last.UpdatedAt.UTC().Format(time.RFC3339Nano),
				AfterID: last.ID.Hex(),
			}
		}

		render.JSON(w, r, response.Ok(page))
	}
}

// IssueWsTicket returns a one-time ticket for opening the CRM socket as
// /api/v1/crm/ws?ticket=..., so the browser doesn't put the API key in the socket URL.
func IssueWsTicket(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		username := cont.GetUser(r.Context()).Username
		ticket, err := handler.IssueWsTicket(username)
		if err != nil {
			log.Error("failed to issue ws ticket", slog.String("error", err.Error()))
			render.Status(r, http.StatusInternalServerError)
			render.JSON(w, r, response.Error("failed to issue ticket"))
			return
		}
		render.JSON(w, r, response.Ok(map[string]string{"ticket": ticket}))
	}
}

// GetChats returns the list of active chats with last message info.
func GetChats(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		username := cont.GetUser(r.Context()).Username
		chats, err := handler.GetActiveChats(username)
		if err != nil {
			log.Error("failed to get active chats", slog.String("error", err.Error()))
			render.Status(r, http.StatusInternalServerError)
			render.JSON(w, r, response.Error("Failed to get chats"))
			return
		}

		if chats == nil {
			chats = []entity.ChatSummary{}
		}

		render.JSON(w, r, response.Ok(chats))
	}
}

// GetMessages returns paginated message history for a specific chat.
func GetMessages(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform := chi.URLParam(r, "platform")
		userID := chi.URLParam(r, "user_id")

		if platform == "" || userID == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("platform and user_id are required"))
			return
		}

		limit := 50
		offset := 0
		if l := r.URL.Query().Get("limit"); l != "" {
			if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 100 {
				limit = v
			}
		}
		if o := r.URL.Query().Get("offset"); o != "" {
			if v, err := strconv.Atoi(o); err == nil && v >= 0 {
				offset = v
			}
		}

		messages, err := handler.GetChatMessages(platform, userID, chatChannel(r), limit, offset)
		if err != nil {
			log.Error("failed to get chat messages",
				slog.String("platform", platform),
				slog.String("user_id", userID),
				slog.String("error", err.Error()),
			)
			render.Status(r, http.StatusInternalServerError)
			render.JSON(w, r, response.Error("Failed to get messages"))
			return
		}

		if messages == nil {
			messages = []entity.ChatMessage{}
		}

		render.JSON(w, r, response.Ok(messages))
	}
}

// SendMessage allows a manager to send a message to a user on any platform and returns
// the stored message (data = ChatMessage; its id addresses later edits and deletions).
// Body: {"text": "...", "author_name": "Олена", "mentions": [{"offset": 0, "length": 5, "user_id": 123}]};
// author_name (optional) signs the message with a bold first line; mentions are optional
// and only accepted for telegram_group chats (see docs/crm-telegram-groups.md).
// reply_to (optional, Telegram chats only, else 400 reply_not_supported) is the id of a
// message of the same chat to quote.
func SendMessage(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform := chi.URLParam(r, "platform")
		userID := chi.URLParam(r, "user_id")

		if platform == "" || userID == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("platform and user_id are required"))
			return
		}

		var req struct {
			Text       string           `json:"text"`
			AuthorName string           `json:"author_name"`
			Mentions   []entity.Mention `json:"mentions"`
			ReplyTo    string           `json:"reply_to"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Text == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.Error("text is required"))
			return
		}

		msg, err := handler.SendCrmMessage(platform, userID, chatChannel(r), req.Text, operatorID(r), req.AuthorName, req.Mentions, req.ReplyTo)
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to send CRM message",
					slog.String("platform", platform),
					slog.String("user_id", userID),
					slog.String("error", err.Error()),
				)
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to send message"))
			}
			return
		}

		render.JSON(w, r, response.Ok(msg))
	}
}

// EditMessage changes the text of a manager message in Telegram and in the CRM; the
// previous text is kept (previous_text, original_text) and edited_at/edited_by are set.
// Endpoint: PUT /api/v1/crm/chats/{platform}/{user_id}/messages/{id}[?channel=]
// Body: {"text": "...", "mentions": [...]} (mentions: telegram_group only; for a file
// message text is its caption and may be empty). Returns the updated message.
func EditMessage(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform, userID, messageID := chi.URLParam(r, "platform"), chi.URLParam(r, "user_id"), chi.URLParam(r, "id")
		var req struct {
			Text     *string          `json:"text"`
			Mentions []entity.Mention `json:"mentions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Text == nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, response.ErrorCode(entity.ErrTextRequired.Code, "text is required"))
			return
		}

		msg, err := handler.EditCrmMessage(platform, userID, chatChannel(r), messageID, *req.Text, operatorID(r), req.Mentions)
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to edit CRM message",
					slog.String("platform", platform),
					slog.String("user_id", userID),
					slog.String("message_id", messageID),
					slog.String("error", err.Error()),
				)
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to edit message"))
			}
			return
		}
		render.JSON(w, r, response.Ok(msg))
	}
}

// DeleteMessage deletes a manager message in Telegram for everyone; the CRM keeps it with
// deleted_at/deleted_by and its text. Repeating the call returns the deleted message.
// Endpoint: DELETE /api/v1/crm/chats/{platform}/{user_id}/messages/{id}[?channel=]
func DeleteMessage(log *slog.Logger, handler Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform, userID, messageID := chi.URLParam(r, "platform"), chi.URLParam(r, "user_id"), chi.URLParam(r, "id")
		msg, err := handler.DeleteCrmMessage(platform, userID, chatChannel(r), messageID, operatorID(r))
		if err != nil {
			if !renderKnownError(w, r, err) {
				log.Error("failed to delete CRM message",
					slog.String("platform", platform),
					slog.String("user_id", userID),
					slog.String("message_id", messageID),
					slog.String("error", err.Error()),
				)
				render.Status(r, http.StatusInternalServerError)
				render.JSON(w, r, response.Error("Failed to delete message"))
			}
			return
		}
		render.JSON(w, r, response.Ok(msg))
	}
}

// crmErrorStatus is the HTTP status of each entity.CrmError code: 404 for a message that
// is not in the chat, 400/422 for a request that can never succeed, 409 for refusals of
// the chat's current state or of Telegram.
var crmErrorStatus = map[string]int{
	entity.ErrMessageNotFound.Code:    http.StatusNotFound,
	entity.ErrTextRequired.Code:       http.StatusBadRequest,
	entity.ErrTextTooLong.Code:        http.StatusUnprocessableEntity,
	entity.ErrEditNotSupported.Code:   http.StatusUnprocessableEntity,
	entity.ErrMessageNotEditable.Code: http.StatusForbidden,
	// A reply that quotes a message the chat does not have, or quotes on Instagram/WhatsApp.
	entity.ErrReplyNotSupported.Code:    http.StatusBadRequest,
	entity.ErrReplyTargetNotFound.Code:  http.StatusBadRequest,
	entity.ErrSendAtInvalid.Code:        http.StatusBadRequest,
	entity.ErrOperatorRequired.Code:     http.StatusBadRequest,
	entity.ErrScheduledNotFound.Code:    http.StatusNotFound,
	entity.ErrScheduledNotAuthor.Code:   http.StatusForbidden,
	entity.ErrScheduledNotPending.Code:  http.StatusConflict,
	entity.ErrReactionInvalid.Code:      http.StatusBadRequest,
	entity.ErrReactionNotAllowed.Code:   http.StatusUnprocessableEntity,
	entity.ErrReactionNotSupported.Code: http.StatusUnprocessableEntity,
}

// isTelegramChat reports whether platform is a Telegram chat (bot, business, group):
// the only chats where replies quote and reactions exist.
func isTelegramChat(platform string) bool {
	return platform == entity.PlatformTelegram ||
		platform == entity.PlatformTelegramBusiness ||
		platform == entity.PlatformTelegramGroup
}

// renderKnownError writes the response for errors whose text is meant for the manager and
// reports whether err was one; other errors are left to the caller (logged, 500).
func renderKnownError(w http.ResponseWriter, r *http.Request, err error) bool {
	if ce, ok := entity.IsCrmError(err); ok {
		status, found := crmErrorStatus[ce.Code]
		if !found {
			status = http.StatusConflict
		}
		render.Status(r, status)
		render.JSON(w, r, response.ErrorCode(ce.Code, ce.Message))
		return true
	}
	switch {
	case errors.Is(err, entity.ErrInvalidMention):
		render.Status(r, http.StatusBadRequest)
		render.JSON(w, r, response.ErrorCode("invalid_mention", err.Error()))
	case errors.Is(err, entity.ErrChannelUnavailable):
		render.Status(r, http.StatusConflict)
		render.JSON(w, r, response.ErrorCode("channel_unavailable", err.Error()))
	case errors.Is(err, entity.ErrGroupUnavailable):
		render.Status(r, http.StatusConflict)
		render.JSON(w, r, response.ErrorCode("group_unavailable", err.Error()))
	default:
		return false
	}
	return true
}
