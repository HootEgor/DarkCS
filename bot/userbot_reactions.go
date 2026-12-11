package bot

import (
	"log/slog"
	"strconv"
	"time"

	"DarkCS/entity"
	"DarkCS/internal/lib/sl"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
)

// Reactions of chat participants, mirrored to the CRM for display only.
//
// Telegram sends message_reaction (one person's full new set of reactions on a message)
// and message_reaction_count (totals of anonymous reactions) only when both are listed in
// allowedUpdates, and in groups only while the bot is an administrator. Private chats with
// the bot deliver them too. Reactions set by bots are never sent, so our own CRM
// reactions (entity.ChatMessage.Reactions) do not come back here. Telegram Business chats
// have no reaction updates in the Bot API at all.

// reactionListener stores participant reactions; implemented by core.Core.
type reactionListener interface {
	SaveParticipantReaction(u entity.ParticipantReactionUpdate) error
	SaveReactionCounts(platform, userID string, tgMessageID int64, counts []entity.ReactionCount) error
}

// SetReactionListener enables mirroring participant reactions to the CRM.
func (b *UserBot) SetReactionListener(l reactionListener) {
	b.reactions = l
}

func (b *UserBot) addReactionHandlers(dispatcher *ext.Dispatcher) {
	if b.reactions == nil {
		return
	}
	dispatcher.AddHandler(updateHandler{
		name:     "message_reaction",
		check:    func(ctx *ext.Context) bool { return ctx.MessageReaction != nil },
		response: b.handleReaction,
	})
	dispatcher.AddHandler(updateHandler{
		name:     "message_reaction_count",
		check:    func(ctx *ext.Context) bool { return ctx.MessageReactionCount != nil },
		response: b.handleReactionCount,
	})
}

// handleReaction stores a participant's new reactions on a relayed message.
func (b *UserBot) handleReaction(_ *tgbotapi.Bot, ctx *ext.Context) error {
	upd := ctx.MessageReaction
	if upd.User != nil && upd.User.Id == b.api.Id {
		return nil
	}
	u, ok := participantReactionUpdate(upd)
	if !ok {
		return nil
	}
	if err := b.reactions.SaveParticipantReaction(u); err != nil {
		b.log.Error("failed to store participant reaction",
			slog.String("platform", u.Platform),
			slog.String("user_id", u.UserID),
			slog.Int64("message_id", u.TgMessageID),
			sl.Err(err),
		)
		return err
	}
	return nil
}

// handleReactionCount stores the anonymous reaction totals of a relayed message.
func (b *UserBot) handleReactionCount(_ *tgbotapi.Bot, ctx *ext.Context) error {
	upd := ctx.MessageReactionCount
	platform := reactionPlatform(&upd.Chat)
	if platform == "" {
		return nil
	}
	userID := strconv.FormatInt(upd.Chat.Id, 10)
	counts := make([]entity.ReactionCount, 0, len(upd.Reactions))
	for _, rc := range upd.Reactions {
		if rc.Type == nil || rc.TotalCount <= 0 {
			continue
		}
		t := rc.Type.MergeReactionType()
		counts = append(counts, entity.ReactionCount{Type: t.Type, Emoji: t.Emoji, CustomEmojiID: t.CustomEmojiId, Count: rc.TotalCount})
	}
	if err := b.reactions.SaveReactionCounts(platform, userID, upd.MessageId, counts); err != nil {
		b.log.Error("failed to store reaction counts",
			slog.String("platform", platform),
			slog.String("user_id", userID),
			slog.Int64("message_id", upd.MessageId),
			sl.Err(err),
		)
		return err
	}
	return nil
}

// reactionPlatform is the CRM platform of a chat that can carry participant reactions:
// a private chat with the bot or a group; "" for anything else (channels).
func reactionPlatform(chat *tgbotapi.Chat) string {
	switch {
	case chat.Type == "private":
		return entity.PlatformTelegram
	case isGroupChat(chat):
		return entity.PlatformTelegramGroup
	}
	return ""
}

// participantReactionUpdate maps a message_reaction update to the stored form: the
// reactor (a user, or the chat an anonymous admin reacted as) and their whole new set of
// reactions; an empty set removes theirs. ok is false for chats that are not relayed and
// for updates without a reactor.
func participantReactionUpdate(upd *tgbotapi.MessageReactionUpdated) (entity.ParticipantReactionUpdate, bool) {
	platform := reactionPlatform(&upd.Chat)
	if platform == "" {
		return entity.ParticipantReactionUpdate{}, false
	}
	at := time.Now().UTC()
	if upd.Date != 0 {
		at = time.Unix(upd.Date, 0).UTC()
	}
	u := entity.ParticipantReactionUpdate{
		Platform:    platform,
		UserID:      strconv.FormatInt(upd.Chat.Id, 10),
		TgMessageID: upd.MessageId,
		At:          at,
	}
	switch {
	case upd.User != nil:
		u.ActorUserID = upd.User.Id
		u.AuthorName = userDisplayName(upd.User)
		u.AuthorUsername = upd.User.Username
	case upd.ActorChat != nil:
		u.ActorChatID = upd.ActorChat.Id
		u.AuthorName = upd.ActorChat.Title
		u.AuthorUsername = upd.ActorChat.Username
	default:
		return entity.ParticipantReactionUpdate{}, false
	}
	for _, r := range upd.NewReaction {
		if r == nil {
			continue
		}
		t := r.MergeReactionType()
		u.Reactions = append(u.Reactions, entity.ParticipantReaction{
			Type:           t.Type,
			Emoji:          t.Emoji,
			CustomEmojiID:  t.CustomEmojiId,
			UserID:         u.ActorUserID,
			ActorChatID:    u.ActorChatID,
			AuthorName:     u.AuthorName,
			AuthorUsername: u.AuthorUsername,
			At:             at,
		})
	}
	return u, true
}
