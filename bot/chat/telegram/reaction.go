package telegram

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"DarkCS/entity"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
)

// Reactions and read marks for CRM chats. These calls are not part of TelegramAPI: the
// real *gotgbot.Bot has them, and keeping them out spares every test fake of the API.
// A messenger over an API without them reports errReactionsUnavailable.

// reactionAPI is the setMessageReaction call. It has no business_connection_id, so a bot
// can react only as itself: in its own private chats and in groups, never as a business
// account.
type reactionAPI interface {
	SetMessageReaction(chatId int64, messageId int64, opts *tgbotapi.SetMessageReactionOpts) (bool, error)
}

// businessReadAPI is the readBusinessMessage call (needs the can_read_messages right).
type businessReadAPI interface {
	ReadBusinessMessage(businessConnectionId string, chatId int64, messageId int64, opts *tgbotapi.ReadBusinessMessageOpts) (bool, error)
}

var errReactionsUnavailable = errors.New("telegram api does not support this call")

// SetReaction sets the bot's reaction on a message (one standard emoji; "" removes it).
// Business messengers refuse with entity.ErrReactionBusiness. Telegram's refusal of the
// emoji maps to entity.ErrReactionInvalid; a missing message or missing rights to the
// same errors as edits.
func (m *Messenger) SetReaction(chatID string, messageID int64, emoji string) error {
	if m.businessConnectionID != "" {
		return entity.ErrReactionBusiness
	}
	api, ok := m.api.(reactionAPI)
	if !ok {
		return errReactionsUnavailable
	}
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	// An empty list (sent as []) clears the reaction.
	reactions := []tgbotapi.ReactionType{}
	if emoji != "" {
		reactions = append(reactions, tgbotapi.ReactionTypeEmoji{Emoji: emoji})
	}
	_, err = api.SetMessageReaction(id, messageID, &tgbotapi.SetMessageReactionOpts{Reaction: reactions})
	return classifyReactionError(err)
}

// MarkBusinessRead marks an incoming message of a business chat, and with it every
// earlier one, as read on behalf of the business account.
func (m *Messenger) MarkBusinessRead(chatID string, messageID int64) error {
	if m.businessConnectionID == "" {
		return errors.New("not a business messenger")
	}
	api, ok := m.api.(businessReadAPI)
	if !ok {
		return errReactionsUnavailable
	}
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	_, err = api.ReadBusinessMessage(m.businessConnectionID, id, messageID, nil)
	return err
}

// classifyReactionError maps Telegram's refusal of a reaction to a CRM error.
func classifyReactionError(err error) error {
	desc, ok := telegramDescription(err)
	if !ok {
		return err
	}
	if strings.Contains(desc, "reaction_invalid") || strings.Contains(desc, "reaction_empty") ||
		strings.Contains(desc, "reactions_too_many") || (strings.Contains(desc, "reaction") && strings.Contains(desc, "invalid")) {
		return fmt.Errorf("%w: %s", entity.ErrReactionInvalid, desc)
	}
	if mapped := classifyCommon(err, desc); mapped != nil {
		return mapped
	}
	return err
}
