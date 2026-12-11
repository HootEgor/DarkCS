package entity

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// Chat platforms. PlatformTelegramBusiness is a private chat of a connected Telegram
// Business (Premium) account and PlatformTelegramGroup a Telegram group (or one forum
// topic of it) the bot was added to: the bot only relays both to the CRM, people reply.
const (
	PlatformTelegram         = "telegram"
	PlatformTelegramBusiness = "telegram_business"
	PlatformTelegramGroup    = "telegram_group"
	PlatformInstagram        = "instagram"
	PlatformWhatsApp         = "whatsapp"
)

// ChatMessage represents a single message in a CRM chat conversation.
//
// A chat is identified by (platform, user_id, channel). Channel is empty for the bot,
// Instagram and WhatsApp chats and is never stored then (legacy documents have no field);
// for telegram_business it is the business account owner's Telegram user id, so one
// client writing to several premium accounts gets a separate chat per account.
// For telegram_group, user_id is the group chat id and channel the forum topic id
// ("1" = General topic, empty for a group without topics), so every topic is its own chat.
type ChatMessage struct {
	ID          primitive.ObjectID `json:"id" bson:"_id,omitempty"`
	Platform    string             `json:"platform" bson:"platform"`
	UserID      string             `json:"user_id" bson:"user_id"`
	Channel     string             `json:"channel,omitempty" bson:"channel,omitempty"`
	ChatID      string             `json:"chat_id" bson:"chat_id"`
	Direction   string             `json:"direction" bson:"direction"` // "incoming" | "outgoing"
	Sender      string             `json:"sender" bson:"sender"`       // "user" | "manager" | "bot"
	Text        string             `json:"text" bson:"text"`
	Attachments []Attachment       `json:"attachments,omitempty" bson:"attachments,omitempty"`
	CreatedAt   time.Time          `json:"created_at" bson:"created_at"`
	// UpdatedAt is the change cursor for incremental consumers (GET /crm/messages): it
	// equals CreatedAt on insert (live or imported) and moves on every later mutation
	// (edit, soft delete, group migration). Never older than CreatedAt.
	UpdatedAt time.Time `json:"updated_at" bson:"updated_at"`
	// TgMessageID is the Telegram message id (all Telegram platforms; bot chat replies only
	// since CRM edit/delete exists); it matches later edits and deduplicates history
	// imported from a Telegram Desktop export.
	TgMessageID int64 `json:"tg_message_id,omitempty" bson:"tg_message_id,omitempty"`
	// TgMessageIDs lists every Telegram message of a CRM reply that went out as several
	// (a text over 4096 characters, several files), first = TgMessageID. Empty when the
	// reply is a single Telegram message. A CRM delete removes all of them.
	TgMessageIDs []int64 `json:"tg_message_ids,omitempty" bson:"tg_message_ids,omitempty"`
	// AuthorID, AuthorName and AuthorUsername identify the member who wrote a group chat
	// message (telegram_group only; a group has many writers, so user_id is not a person).
	// The CRM chooses whether to show the display name or the @username.
	// On a manager reply AuthorName is the author_name signature the CRM sent: Text stays
	// the bare text and the signature is rendered (bold first line) only in the messenger,
	// also on later edits.
	AuthorID       int64  `json:"author_id,omitempty" bson:"author_id,omitempty"`
	AuthorName     string `json:"author_name,omitempty" bson:"author_name,omitempty"`
	AuthorUsername string `json:"author_username,omitempty" bson:"author_username,omitempty"`
	// Imported marks messages loaded from a chat history export rather than received live.
	Imported bool `json:"imported,omitempty" bson:"imported,omitempty"`
	// EditedAt, OriginalText, PreviousText and DeletedAt record edits and deletions, made in
	// Telegram (mirrored) or by a manager through the CRM. Deleted messages are kept (soft
	// delete, Text unchanged) so the CRM keeps a record for history and dialogue analysis.
	// OriginalText is the text before the first edit, PreviousText the text before the
	// latest one. EditedBy/DeletedBy are the X-Operator-Id of a CRM edit/delete (empty when
	// done in Telegram or without the header).
	EditedAt     *time.Time `json:"edited_at,omitempty" bson:"edited_at,omitempty"`
	OriginalText string     `json:"original_text,omitempty" bson:"original_text,omitempty"`
	PreviousText string     `json:"previous_text,omitempty" bson:"previous_text,omitempty"`
	EditedBy     string     `json:"edited_by,omitempty" bson:"edited_by,omitempty"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty" bson:"deleted_at,omitempty"`
	DeletedBy    string     `json:"deleted_by,omitempty" bson:"deleted_by,omitempty"`
	// OperatorID identifies the CRM operator who sent a manager reply (the X-Operator-Id
	// request header); empty for bot, client and imported messages.
	OperatorID string `json:"operator_id,omitempty" bson:"operator_id,omitempty"`
	// Mentions are the member mentions of a CRM reply to a Telegram group (offsets in
	// UTF-16 code units of Text), so the CRM can render them as links.
	Mentions []Mention `json:"mentions,omitempty" bson:"mentions,omitempty"`
	// ReplyTo is the message this one answers with a quote (Telegram platforms only): set
	// on CRM replies sent with reply_to and on incoming Telegram replies.
	ReplyTo *ReplyRef `json:"reply_to,omitempty" bson:"reply_to,omitempty"`
	// Reactions are the reactions our side put on the message through the CRM (incoming
	// bot and group messages only). Telegram lets a bot set one reaction per message, so
	// there is at most one entry.
	Reactions []Reaction `json:"reactions,omitempty" bson:"reactions,omitempty"`
	// ParticipantReactions are the reactions chat participants (the client, group members)
	// put on the message in Telegram, one entry per reaction per person; ReactionCounts are
	// the totals Telegram reports for anonymous reactions. Both are display-only: they
	// never move updated_at, so the change feed (GET /crm/messages) and the dialog
	// analysis fed from it do not see them. Kept apart from Reactions so CRM builds that
	// read reactions[0] as the manager's own reaction keep working.
	ParticipantReactions []ParticipantReaction `json:"participant_reactions,omitempty" bson:"participant_reactions,omitempty"`
	ReactionCounts       []ReactionCount       `json:"reaction_counts,omitempty" bson:"reaction_counts,omitempty"`
	UserName             string                `json:"user_name,omitempty" bson:"-"`
	MessengerName        string                `json:"messenger_name,omitempty" bson:"-"`
	ContactKey           string                `json:"contact_key,omitempty" bson:"-"`
	// UserPhone is the phone a registered user shared with the bot; filled only on the
	// incremental feed (GET /crm/messages), where consumers match people by it.
	UserPhone string `json:"user_phone,omitempty" bson:"-"`
}

// ReplyPreviewLength caps ReplyRef.Text (runes): the CRM shows a one-line quote, the
// full target is reachable by its id.
const ReplyPreviewLength = 200

// ReplyRef describes the quoted message of a reply. ID is the CRM id (hex) of the stored
// target; it is empty when the target is not stored (an incoming reply to a message we
// never saw), and then Text comes from Telegram's copy of the target. Sender is "user"
// for the client's (or a group member's) messages and "manager" for our side (managers,
// the business account owner, the bot). The snapshot is not updated when the target is
// edited later.
type ReplyRef struct {
	ID         string `json:"id" bson:"id,omitempty"`
	Text       string `json:"text" bson:"text,omitempty"`
	Sender     string `json:"sender" bson:"sender,omitempty"`
	AuthorName string `json:"author_name" bson:"author_name,omitempty"`
	// TgMessageID is the Telegram id of the target; it is how incoming replies are matched
	// to stored messages and is not part of the CRM contract.
	TgMessageID int64 `json:"-" bson:"tg_message_id,omitempty"`
}

// NewReplyRef builds the quote of a stored message: its text cut to ReplyPreviewLength
// runes, or the first attachment's file name when it has no text.
func NewReplyRef(target *ChatMessage) *ReplyRef {
	sender := "manager"
	if target.Sender == "user" {
		sender = "user"
	}
	text := target.Text
	if text == "" && len(target.Attachments) > 0 {
		text = target.Attachments[0].Filename
	}
	return &ReplyRef{
		ID:          target.ID.Hex(),
		Text:        ReplyPreview(text),
		Sender:      sender,
		AuthorName:  target.AuthorName,
		TgMessageID: target.TgMessageID,
	}
}

// ReplyPreview cuts text to ReplyPreviewLength runes.
func ReplyPreview(text string) string {
	if r := []rune(text); len(r) > ReplyPreviewLength {
		return string(r[:ReplyPreviewLength])
	}
	return text
}

// Reaction is an emoji reaction our side put on a message through the CRM. OperatorID is
// the X-Operator-Id of the manager, AuthorName the name the CRM sent with it.
type Reaction struct {
	Emoji      string    `json:"emoji" bson:"emoji"`
	OperatorID string    `json:"operator_id,omitempty" bson:"operator_id,omitempty"`
	AuthorName string    `json:"author_name,omitempty" bson:"author_name,omitempty"`
	At         time.Time `json:"at" bson:"at"`
}

// Telegram reaction types (ReactionType.type).
const (
	ReactionTypeEmoji       = "emoji"
	ReactionTypeCustomEmoji = "custom_emoji"
	ReactionTypePaid        = "paid"
)

// ParticipantReaction is one reaction a chat participant put on a message in Telegram
// (message_reaction update). The reactor is UserID, or ActorChatID when they reacted
// anonymously on behalf of a chat; AuthorName is their display name (the chat title for
// an actor chat). Emoji is set for type "emoji", CustomEmojiID for "custom_emoji", "paid"
// (a Telegram Stars reaction) has neither.
type ParticipantReaction struct {
	Type           string    `json:"type" bson:"type"`
	Emoji          string    `json:"emoji,omitempty" bson:"emoji,omitempty"`
	CustomEmojiID  string    `json:"custom_emoji_id,omitempty" bson:"custom_emoji_id,omitempty"`
	UserID         int64     `json:"user_id,omitempty" bson:"user_id,omitempty"`
	ActorChatID    int64     `json:"actor_chat_id,omitempty" bson:"actor_chat_id,omitempty"`
	AuthorName     string    `json:"author_name,omitempty" bson:"author_name,omitempty"`
	AuthorUsername string    `json:"author_username,omitempty" bson:"author_username,omitempty"`
	At             time.Time `json:"at" bson:"at"`
}

// ReactionCount is the total of one anonymous reaction on a message
// (message_reaction_count update), fields as in ParticipantReaction.
type ReactionCount struct {
	Type          string `json:"type" bson:"type"`
	Emoji         string `json:"emoji,omitempty" bson:"emoji,omitempty"`
	CustomEmojiID string `json:"custom_emoji_id,omitempty" bson:"custom_emoji_id,omitempty"`
	Count         int64  `json:"count" bson:"count"`
}

// ParticipantReactionUpdate is one person's full set of reactions on a message after a
// change (Telegram sends the whole new list: empty = all removed). The message is found
// by Platform, UserID (the chat id) and TgMessageID.
type ParticipantReactionUpdate struct {
	Platform       string
	UserID         string
	TgMessageID    int64
	ActorUserID    int64
	ActorChatID    int64
	AuthorName     string
	AuthorUsername string
	Reactions      []ParticipantReaction
	At             time.Time
}

// ChatKey returns the unique "platform:user_id[:channel]" key of a chat. Legacy chats
// (empty channel) keep the old two-part key.
func ChatKey(platform, userID, channel string) string {
	if channel == "" {
		return platform + ":" + userID
	}
	return platform + ":" + userID + ":" + channel
}

// ChatReadReceipt tracks the last time a CRM user marked a chat as read.
type ChatReadReceipt struct {
	Username string    `json:"username" bson:"username"`
	Platform string    `json:"platform" bson:"platform"`
	UserID   string    `json:"user_id" bson:"user_id"`
	Channel  string    `json:"channel,omitempty" bson:"channel,omitempty"`
	ReadAt   time.Time `json:"read_at" bson:"read_at"`
}

// ChatSummary represents a chat summary for the CRM chat list.
//
// ContactKey groups the chats of one person: the user UUID when a registered user is
// linked, "tg:<telegram id>" for unlinked Telegram bot/business chats (they share the id),
// otherwise "platform:user_id". The CRM shows a channel picker when a key has several chats.
type ChatSummary struct {
	Platform      string    `json:"platform" bson:"platform"`
	UserID        string    `json:"user_id" bson:"user_id"`
	Channel       string    `json:"channel,omitempty" bson:"channel,omitempty"`
	ChannelName   string    `json:"channel_name,omitempty" bson:"-"`
	ContactKey    string    `json:"contact_key" bson:"-"`
	UserName      string    `json:"user_name" bson:"user_name"`
	MessengerName string    `json:"messenger_name" bson:"messenger_name"`
	LastMessage   string    `json:"last_message" bson:"last_message"`
	LastTime      time.Time `json:"last_time" bson:"last_time"`
	Unread        int       `json:"unread" bson:"unread"`
	// LastIncomingAt and IncomingCount come from the stored chat summary and let the
	// unread count skip chats with nothing new; they are not sent to the CRM.
	LastIncomingAt *time.Time `json:"-" bson:"last_incoming_at,omitempty"`
	IncomingCount  int        `json:"-" bson:"incoming_count"`
}
