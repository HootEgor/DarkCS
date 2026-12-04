package telegram

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"DarkCS/entity"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
)

// Editing and deleting sent messages for CRM manager replies. Each messenger acts in its
// own context: the bot's private chat, a business account (business_connection_id) or a
// group. Telegram's refusals are translated into entity.CrmError values whose text the
// CRM shows to the manager; Telegram's own description stays in the wrapped error.

// EditText replaces the text of a sent message. With mentions or boldLen > 0 the text is
// sent with entities (as SendTextWithMentions); otherwise as HTML with a plain-text
// retry on a markup error, the same as SendText. Telegram's "message is not modified" is
// not an error.
func (m *Messenger) EditText(chatID string, messageID int64, text string, mentions []entity.Mention, boldLen int) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	opts := &tgbotapi.EditMessageTextOpts{
		BusinessConnectionId: m.businessConnectionID,
		ChatId:               id,
		MessageId:            messageID,
	}
	if len(mentions) > 0 || boldLen > 0 {
		opts.Entities = textEntities(mentions, boldLen)
		_, _, err = m.api.EditMessageText(text, opts)
	} else {
		opts.ParseMode = "HTML"
		_, _, err = m.api.EditMessageText(text, opts)
		if isParseError(err) {
			opts.ParseMode = ""
			_, _, err = m.api.EditMessageText(text, opts)
		}
	}
	return classifyEditError(err)
}

// EditCaption replaces the caption of a sent file; html marks a signed (escaped) caption.
func (m *Messenger) EditCaption(chatID string, messageID int64, caption string, html bool) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	opts := &tgbotapi.EditMessageCaptionOpts{
		BusinessConnectionId: m.businessConnectionID,
		ChatId:               id,
		MessageId:            messageID,
		Caption:              caption,
	}
	if html {
		opts.ParseMode = "HTML"
	}
	_, _, err = m.api.EditMessageCaption(opts)
	return classifyEditError(err)
}

// DeleteMessages deletes sent messages for everyone. A business messenger deletes on behalf
// of the account (deleteBusinessMessages, needs the owner's delete right); the bot and
// group messengers delete as the bot (Telegram allows that only within 48 hours).
func (m *Messenger) DeleteMessages(chatID string, messageIDs []int64) error {
	if len(messageIDs) == 0 {
		return nil
	}
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	switch {
	case m.businessConnectionID != "":
		_, err = m.api.DeleteBusinessMessages(m.businessConnectionID, messageIDs, nil)
	case len(messageIDs) == 1:
		// deleteMessage reports why a message can't be deleted; deleteMessages may not.
		_, err = m.api.DeleteMessage(id, messageIDs[0], nil)
	default:
		_, err = m.api.DeleteMessages(id, messageIDs, nil)
	}
	return classifyDeleteError(err)
}

// classifyEditError maps Telegram's refusal of an edit to a CRM error.
func classifyEditError(err error) error {
	desc, ok := telegramDescription(err)
	if !ok {
		return err
	}
	switch {
	case strings.Contains(desc, "message is not modified"):
		return nil
	case strings.Contains(desc, "too long"), strings.Contains(desc, "too_long"):
		return fmt.Errorf("%w: %s", entity.ErrTextTooLong, desc)
	}
	if mapped := classifyCommon(err, desc); mapped != nil {
		return mapped
	}
	if strings.Contains(desc, "can't be edited") || strings.Contains(desc, "message_edit_time_expired") {
		return fmt.Errorf("%w: %s", entity.ErrTgEditForbidden, desc)
	}
	return err
}

// classifyDeleteError maps Telegram's refusal of a deletion to a CRM error.
func classifyDeleteError(err error) error {
	desc, ok := telegramDescription(err)
	if !ok {
		return err
	}
	if mapped := classifyCommon(err, desc); mapped != nil {
		return mapped
	}
	if strings.Contains(desc, "can't be deleted") || strings.Contains(desc, "message_delete_forbidden") {
		return fmt.Errorf("%w: %s", entity.ErrTgDeleteForbidden, desc)
	}
	return err
}

// classifyCommon maps refusals shared by edits and deletions: a missing message and
// missing rights. It returns nil when desc is neither.
func classifyCommon(err error, desc string) error {
	switch {
	case strings.Contains(desc, "not found") && strings.Contains(desc, "message"):
		return fmt.Errorf("%w: %s", entity.ErrTgMessageGone, desc)
	case strings.Contains(desc, "not enough rights"),
		strings.Contains(desc, "have no rights"),
		strings.Contains(desc, "need administrator rights"),
		strings.Contains(desc, "business_connection_invalid"),
		strings.Contains(desc, "business_connection_not_allowed"),
		strings.Contains(desc, "bot_access_forbidden"),
		strings.Contains(desc, "chat_admin_required"),
		strings.Contains(desc, "chat_write_forbidden"),
		strings.Contains(desc, "bot was kicked"),
		strings.Contains(desc, "bot is not a member"),
		strings.Contains(desc, "bot was blocked"):
		return fmt.Errorf("%w: %s", entity.ErrTgNoRights, desc)
	}
	var tgErr *tgbotapi.TelegramError
	if errors.As(err, &tgErr) && tgErr.Code == 403 {
		return fmt.Errorf("%w: %s", entity.ErrTgNoRights, desc)
	}
	return nil
}

// telegramDescription returns Telegram's lower-cased error description when err is a
// Telegram API refusal.
func telegramDescription(err error) (string, bool) {
	var tgErr *tgbotapi.TelegramError
	if err == nil || !errors.As(err, &tgErr) {
		return "", false
	}
	return strings.ToLower(tgErr.Description), true
}
