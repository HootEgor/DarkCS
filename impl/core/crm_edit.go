package core

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/bot/chat"
	"DarkCS/entity"
	"DarkCS/internal/lib/fileurl"
)

// Editing and deleting manager replies through the CRM (Telegram chats only). Any manager
// may change any manager message, never a client or bot one. The change is made in
// Telegram first; only when Telegram accepts it is the stored message updated (edit:
// previous/original text kept; delete: soft delete, text kept) and CRM clients notified
// with message_edited / message_deleted carrying the full message. Telegram refusals come
// back as entity.CrmError for the manager.

// Telegram limits after entity parsing: message text and media caption.
const (
	tgTextLimit    = chat.TelegramTextLimit
	tgCaptionLimit = 1024
)

// messageEditor is implemented by messengers that can change sent messages (Telegram).
type messageEditor interface {
	EditText(chatID string, messageID int64, text string, mentions []entity.Mention, boldLen int) error
	EditCaption(chatID string, messageID int64, caption string, html bool) error
	DeleteMessages(chatID string, messageIDs []int64) error
}

// EditCrmMessage replaces the text (or a file's caption) of a manager message in Telegram
// and in the CRM, and returns the updated message. The author signature of the original
// send is kept. mentions are allowed in group chats only and replace the old ones.
func (c *Core) EditCrmMessage(platform, userID, channel, messageID, text, operatorID string, mentions []entity.Mention) (*entity.ChatMessage, error) {
	msg, err := c.changeableCrmMessage(platform, userID, channel, messageID)
	if err != nil {
		return nil, err
	}
	if msg.DeletedAt != nil {
		return nil, entity.ErrMessageDeleted
	}
	isFile := len(msg.Attachments) > 0
	if text == "" && !isFile {
		return nil, entity.ErrTextRequired
	}
	if len(mentions) > 0 {
		if platform != entity.PlatformTelegramGroup || isFile {
			return nil, fmt.Errorf("%w: mentions are only supported in %s text messages", entity.ErrInvalidMention, entity.PlatformTelegramGroup)
		}
		if err := entity.ValidateMentions(text, mentions); err != nil {
			return nil, err
		}
	}
	if text == msg.Text && slices.Equal(mentions, msg.Mentions) {
		return c.presentMessage(msg), nil // nothing to change; Telegram would refuse "not modified"
	}

	editor, err := c.crmMessageEditor(platform, userID, channel)
	if err != nil {
		return nil, err
	}
	author := msg.AuthorName
	switch {
	case isFile:
		if utf8.RuneCountInString(entity.SignedPlainText(author, text)) > tgCaptionLimit {
			return nil, entity.ErrTextTooLong
		}
		if author != "" {
			err = editor.EditCaption(userID, msg.TgMessageID, entity.SignedTelegramHTML(author, text), true)
		} else {
			err = editor.EditCaption(userID, msg.TgMessageID, text, false)
		}
	case len(msg.TgMessageIDs) > 1:
		return nil, entity.ErrEditMultipart
	case len(mentions) > 0:
		full, shifted, boldLen := entity.SignMentions(author, text, mentions)
		if err := entity.ValidateMentions(full, shifted); err != nil {
			return nil, err
		}
		err = editor.EditText(userID, msg.TgMessageID, full, shifted, boldLen)
	default:
		if utf8.RuneCountInString(entity.SignedPlainText(author, text)) > tgTextLimit {
			return nil, entity.ErrTextTooLong
		}
		out := text
		if author != "" {
			out = entity.SignedTelegramHTML(author, text)
		}
		err = editor.EditText(userID, msg.TgMessageID, out, nil, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("edit message %s in %s/%s: %w", messageID, platform, userID, err)
	}

	updated, err := c.repo.EditCrmChatMessage(msg.ID, text, mentions, operatorID, time.Now())
	if err != nil {
		return nil, fmt.Errorf("store edited message %s: %w", messageID, err)
	}
	if updated == nil {
		// Deleted while Telegram was being asked; the Telegram edit is harmless.
		return nil, entity.ErrMessageDeleted
	}
	updated = c.presentMessage(updated)
	if c.wsHub != nil {
		c.wsHub.BroadcastMessageEdited(*updated)
	}
	return updated, nil
}

// DeleteCrmMessage deletes a manager message in Telegram for everyone (every part of a
// reply sent as several messages) and marks it deleted in the CRM, keeping its text.
// Deleting an already deleted message returns it unchanged; a message already gone from
// Telegram is just marked.
func (c *Core) DeleteCrmMessage(platform, userID, channel, messageID, operatorID string) (*entity.ChatMessage, error) {
	msg, err := c.changeableCrmMessage(platform, userID, channel, messageID)
	if err != nil {
		return nil, err
	}
	if msg.DeletedAt != nil {
		return c.presentMessage(msg), nil
	}

	editor, err := c.crmMessageEditor(platform, userID, channel)
	if err != nil {
		return nil, err
	}
	ids := msg.TgMessageIDs
	if len(ids) == 0 {
		ids = []int64{msg.TgMessageID}
	}
	if err := editor.DeleteMessages(userID, ids); err != nil {
		if !errors.Is(err, entity.ErrTgMessageGone) {
			return nil, fmt.Errorf("delete message %s in %s/%s: %w", messageID, platform, userID, err)
		}
		c.log.Info("CRM delete: message already gone from Telegram",
			slog.String("message_id", messageID),
			slog.String("error", err.Error()),
		)
	}

	deleted, err := c.repo.MarkChatMessageDeleted(msg.ID, operatorID, time.Now())
	if err != nil {
		return nil, fmt.Errorf("store deleted message %s: %w", messageID, err)
	}
	if deleted == nil {
		// Marked meanwhile (a mirrored Telegram deletion): return what is stored.
		if deleted, err = c.repo.GetChatMessage(msg.ID); err != nil || deleted == nil {
			return nil, fmt.Errorf("reload deleted message %s: %w", messageID, err)
		}
		return c.presentMessage(deleted), nil
	}
	deleted = c.presentMessage(deleted)
	if c.wsHub != nil {
		c.wsHub.BroadcastMessageDeleted(*deleted)
	}
	return deleted, nil
}

// changeableCrmMessage loads the message a manager wants to edit or delete and checks it
// may be changed: it belongs to the addressed chat, is a manager message of a Telegram
// chat and has its Telegram id.
func (c *Core) changeableCrmMessage(platform, userID, channel, messageID string) (*entity.ChatMessage, error) {
	if !isTelegramPlatform(platform) {
		return nil, entity.ErrEditNotSupported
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
	if msg.Sender != "manager" {
		return nil, entity.ErrMessageNotEditable
	}
	if msg.TgMessageID == 0 {
		return nil, entity.ErrTgMessageUnknown
	}
	return msg, nil
}

// crmMessageEditor returns the messenger of a chat as a messageEditor. Business chats go
// through the premium account's connection (as for replies), groups through the bot.
func (c *Core) crmMessageEditor(platform, userID, channel string) (messageEditor, error) {
	messenger, err := c.crmMessenger(platform, userID, channel)
	if err != nil {
		return nil, err
	}
	editor, ok := messenger.(messageEditor)
	if !ok {
		return nil, entity.ErrEditNotSupported
	}
	return editor, nil
}

// presentMessage prepares a stored message for the CRM: signed attachment URLs and the
// chat's user names.
func (c *Core) presentMessage(msg *entity.ChatMessage) *entity.ChatMessage {
	for i := range msg.Attachments {
		msg.Attachments[i].URL = fileurl.SignURL(msg.Attachments[i].FileID.Hex(), c.signingSecret, 15*time.Minute)
	}
	c.enrichMessageUser(msg)
	return msg
}
