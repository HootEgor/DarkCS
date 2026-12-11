package core

import (
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/entity"
	"DarkCS/internal/lib/safego"
)

// Reactions and read marks that the CRM pushes to Telegram.
//
// A manager can react to an incoming message of a bot or group chat; the bot reacts as
// itself (one reaction per message, Telegram's standard emoji only). Business chats are
// excluded: the Bot API's setMessageReaction takes no business_connection_id, so the bot
// cannot react as the business account. Reading a business chat in the CRM marks it read
// in Telegram for the account (readBusinessMessage).

type (
	// reactionSetter sets the bot's reaction on a message ("" removes it).
	reactionSetter interface {
		SetReaction(chatID string, messageID int64, emoji string) error
	}
	// businessReadMarker marks a business chat read up to a message.
	businessReadMarker interface {
		MarkBusinessRead(chatID string, messageID int64) error
	}
)

// ReactToCrmMessage sets (or with emoji "" removes) our reaction on an incoming message
// in Telegram and stores it on the message, replacing the previous one, then broadcasts
// message_reaction with the updated message. authorName is the manager's display name.
func (c *Core) ReactToCrmMessage(platform, userID, channel, messageID, emoji, operatorID, authorName string) (*entity.ChatMessage, error) {
	switch platform {
	case entity.PlatformTelegram, entity.PlatformTelegramGroup:
	case entity.PlatformTelegramBusiness:
		return nil, entity.ErrReactionBusiness
	default:
		return nil, entity.ErrReactionNotSupported
	}
	id, err := primitive.ObjectIDFromHex(messageID)
	if err != nil {
		return nil, entity.ErrMessageNotFound
	}
	msg, err := c.repo.GetChatMessage(id)
	if err != nil {
		return nil, fmt.Errorf("get message %s: %w", messageID, err)
	}
	if msg == nil || msg.Platform != platform || msg.UserID != userID || msg.Channel != channel {
		return nil, entity.ErrMessageNotFound
	}
	if msg.Direction != "incoming" {
		return nil, entity.ErrReactionNotAllowed
	}
	if msg.DeletedAt != nil {
		return nil, entity.ErrMessageDeleted
	}
	if msg.TgMessageID == 0 {
		return nil, entity.ErrTgMessageUnknown
	}

	messenger, err := c.crmMessenger(platform, userID, channel)
	if err != nil {
		return nil, err
	}
	setter, ok := messenger.(reactionSetter)
	if !ok {
		return nil, entity.ErrReactionNotSupported
	}
	if err := setter.SetReaction(userID, msg.TgMessageID, emoji); err != nil {
		return nil, fmt.Errorf("set reaction on message %s in %s/%s: %w", messageID, platform, userID, err)
	}

	var reactions []entity.Reaction
	if emoji != "" {
		reactions = []entity.Reaction{{
			Emoji:      emoji,
			OperatorID: operatorID,
			AuthorName: entity.NormalizeAuthorName(authorName),
			At:         time.Now().UTC(),
		}}
	}
	updated, err := c.repo.SetChatMessageReactions(msg.ID, reactions)
	if err != nil {
		return nil, fmt.Errorf("store reaction on message %s: %w", messageID, err)
	}
	if updated == nil {
		return nil, entity.ErrMessageNotFound
	}
	updated = c.presentMessage(updated)
	if c.wsHub != nil {
		c.wsHub.BroadcastMessageReaction(*updated)
	}
	return updated, nil
}

// Reactions of chat participants arrive from Telegram (bot/userbot_reactions.go): the
// client in a private chat with the bot, members of groups where the bot is an admin.
// They are stored apart from our own reactions and only shown in the CRM chat; the
// repository keeps them out of the change feed the dialog analysis reads.

// SaveParticipantReaction stores one person's current reactions on a relayed message and
// broadcasts message_reaction with the updated message. Reactions on messages that are
// not stored (not relayed, or older than the relay) are ignored.
func (c *Core) SaveParticipantReaction(u entity.ParticipantReactionUpdate) error {
	updated, err := c.repo.SetParticipantReactions(u)
	if err != nil {
		return fmt.Errorf("store reaction on %s/%s message %d: %w", u.Platform, u.UserID, u.TgMessageID, err)
	}
	c.broadcastReaction(updated)
	return nil
}

// SaveReactionCounts stores the anonymous reaction totals of a relayed message and
// broadcasts message_reaction; unknown messages are ignored.
func (c *Core) SaveReactionCounts(platform, userID string, tgMessageID int64, counts []entity.ReactionCount) error {
	updated, err := c.repo.SetReactionCounts(platform, userID, tgMessageID, counts)
	if err != nil {
		return fmt.Errorf("store reaction counts on %s/%s message %d: %w", platform, userID, tgMessageID, err)
	}
	c.broadcastReaction(updated)
	return nil
}

// broadcastReaction sends message_reaction with the message as the CRM shows it.
func (c *Core) broadcastReaction(msg *entity.ChatMessage) {
	if msg == nil || c.wsHub == nil {
		return
	}
	c.wsHub.BroadcastMessageReaction(*c.presentMessage(msg))
}

// syncBusinessRead marks a Telegram Business chat read for the account up to the newest
// incoming message the CRM receipt (readAt) covers; Telegram marks everything before it
// read too. Runs in the background after a read receipt: failures (connection disabled
// meanwhile, no can_read_messages right, chat inactive for 24 hours) are only logged.
func (c *Core) syncBusinessRead(userID, channel string, readAt time.Time) {
	if c.businessMessenger == nil {
		return
	}
	ownerID, err := strconv.ParseInt(channel, 10, 64)
	if err != nil || ownerID == 0 {
		return
	}
	conn, err := c.repo.GetBusinessConnectionByOwner(ownerID)
	if err != nil {
		c.log.Error("business read sync: get connection", slog.String("channel", channel), slog.String("error", err.Error()))
		return
	}
	if conn == nil || !conn.IsEnabled {
		return
	}
	tgID, err := c.repo.LatestIncomingTgMessageID(entity.PlatformTelegramBusiness, userID, channel, readAt)
	if err != nil {
		c.log.Error("business read sync: find last incoming message",
			slog.String("user_id", userID),
			slog.String("channel", channel),
			slog.String("error", err.Error()),
		)
		return
	}
	if tgID == 0 {
		return
	}
	marker, ok := c.businessMessenger(conn.ConnectionID).(businessReadMarker)
	if !ok {
		return
	}
	if err := marker.MarkBusinessRead(userID, tgID); err != nil {
		c.log.Warn("business read sync: Telegram refused readBusinessMessage",
			slog.String("user_id", userID),
			slog.String("channel", channel),
			slog.Int64("tg_message_id", tgID),
			slog.String("error", err.Error()),
		)
	}
}

// startBusinessReadSync runs syncBusinessRead in the background for a business chat.
func (c *Core) startBusinessReadSync(platform, userID, channel string, readAt time.Time) {
	if platform != entity.PlatformTelegramBusiness || c.repo == nil {
		return
	}
	safego.Go(c.log, "business read sync", func() { c.syncBusinessRead(userID, channel, readAt) })
}
