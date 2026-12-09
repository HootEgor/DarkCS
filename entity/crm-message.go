package entity

import (
	"errors"
	"html"
	"strings"
	"unicode/utf16"
)

// CrmError is a refusal of a CRM message action (edit, delete) that the CRM shows to the
// manager as is: Code is stable for client logic, Message is the Ukrainian text for the
// manager. Telegram refusals are wrapped as fmt.Errorf("%w: <telegram text>", ErrX), so
// errors.As still finds the CrmError while the log keeps Telegram's own description.
type CrmError struct {
	Code    string
	Message string
}

func (e *CrmError) Error() string { return e.Message }

// Refusals of PUT/DELETE /crm/chats/{platform}/{user_id}/messages/{id}. The HTTP status of
// each code is chosen by the handler (crm.crmErrorStatus).
var (
	ErrMessageNotFound = &CrmError{"message_not_found", "Повідомлення не знайдено в цьому чаті"}
	// ErrMessageNotEditable: only manager messages may be changed, never client or bot ones.
	ErrMessageNotEditable = &CrmError{"message_not_editable", "Можна змінювати лише повідомлення менеджерів"}
	ErrMessageDeleted     = &CrmError{"message_deleted", "Повідомлення вже видалено"}
	// ErrEditNotSupported: the platform (Instagram, WhatsApp) has no edit/delete API we use.
	ErrEditNotSupported = &CrmError{"edit_not_supported", "Редагування та видалення доступні лише для чатів Telegram"}
	// ErrTgMessageUnknown: the message was stored without its Telegram id (sent before ids
	// were kept, or imported), so there is nothing to change in Telegram.
	ErrTgMessageUnknown = &CrmError{"tg_message_unknown", "Повідомлення надіслане до підтримки редагування — змінити його в Telegram неможливо"}
	// ErrEditMultipart: a long text went out as several Telegram messages and cannot be
	// edited as one; it can still be deleted.
	ErrEditMultipart = &CrmError{"edit_multipart", "Довге повідомлення надіслане кількома частинами — його можна лише видалити"}
	ErrTextRequired  = &CrmError{"text_required", "Текст повідомлення не може бути порожнім"}
	ErrTextTooLong   = &CrmError{"text_too_long", "Текст задовгий для одного повідомлення Telegram (4096 символів, підпис до файлу — 1024)"}
	// ErrTgEditForbidden: Telegram refused the edit (business chats: only within 24 hours of
	// the client's last message; some message types cannot be edited at all).
	ErrTgEditForbidden = &CrmError{"tg_edit_forbidden", "Telegram не дозволив змінити повідомлення (у business-чатах — лише протягом 24 год після останнього повідомлення клієнта)"}
	// ErrTgDeleteForbidden: Telegram refused the deletion, normally because the message is
	// older than 48 hours.
	ErrTgDeleteForbidden = &CrmError{"tg_delete_forbidden", "Telegram не дозволив видалити повідомлення: видаляти можна лише протягом 48 год після надсилання"}
	// ErrTgNoRights: the bot lacks the right (business account without can_edit/can_delete,
	// group where the bot is not an admin or was removed).
	ErrTgNoRights = &CrmError{"tg_no_rights", "Бот не має прав на цю дію: для business-акаунта потрібні права на редагування/видалення повідомлень, у групі — права адміністратора"}
	// ErrTgMessageGone: Telegram no longer has the message (deleted on the Telegram side).
	ErrTgMessageGone = &CrmError{"tg_message_not_found", "Повідомлення вже немає в Telegram"}
)

// Refusals of replies with a quote (reply_to on send and schedule).
var (
	// ErrReplyNotSupported: Instagram and WhatsApp replies cannot quote a message.
	ErrReplyNotSupported = &CrmError{"reply_not_supported", "Відповідь із цитатою доступна лише в чатах Telegram"}
	// ErrReplyTargetNotFound: reply_to is not a message of the addressed chat.
	ErrReplyTargetNotFound = &CrmError{"reply_target_not_found", "Повідомлення, на яке ви відповідаєте, не знайдено в цьому чаті"}
)

// Refusals of scheduled messages (/crm/chats/{platform}/{user_id}/schedule, /crm/scheduled/{id}).
var (
	ErrSendAtInvalid = &CrmError{"invalid_send_at", "Час надсилання має бути щонайменше через 1 хвилину і не пізніше ніж через 365 днів"}
	// ErrOperatorRequired: a scheduled message is changed only by its author, who is known
	// by X-Operator-Id, so scheduling without the header is refused.
	ErrOperatorRequired   = &CrmError{"operator_required", "Не вказано оператора (заголовок X-Operator-Id)"}
	ErrScheduledNotFound  = &CrmError{"scheduled_not_found", "Заплановане повідомлення не знайдено"}
	ErrScheduledNotAuthor = &CrmError{"scheduled_not_author", "Змінити чи скасувати заплановане повідомлення може лише його автор"}
	// ErrScheduledNotPending: the message is being sent, was sent, failed or was canceled.
	ErrScheduledNotPending = &CrmError{"scheduled_not_pending", "Повідомлення вже надсилається, надіслане або скасоване"}
)

// IsCrmError reports whether err wraps a CrmError and returns it.
func IsCrmError(err error) (*CrmError, bool) {
	var ce *CrmError
	if errors.As(err, &ce) {
		return ce, true
	}
	return nil, false
}

// SignedTelegramHTML renders a manager message signed by its author for Telegram's HTML
// parse mode: the author's name bold on the first line, then the text. Both parts are
// escaped, so a signed message is always literal text (unsigned messages keep the old
// behaviour where the CRM may send HTML markup). An empty text gives just the name.
func SignedTelegramHTML(author, text string) string {
	s := "<b>" + html.EscapeString(author) + "</b>"
	if text != "" {
		s += "\n" + html.EscapeString(text)
	}
	return s
}

// SignedPlainText is SignedTelegramHTML for platforms without markup (Instagram, WhatsApp).
func SignedPlainText(author, text string) string {
	if text == "" {
		return author
	}
	return author + "\n" + text
}

// SignMentions prefixes a mention message with the author's line: it returns the full
// text, the mentions shifted past the prefix and the UTF-16 length of the name, which the
// Telegram messenger turns into a bold entity (entities and parse_mode cannot be mixed).
func SignMentions(author, text string, mentions []Mention) (string, []Mention, int) {
	if author == "" {
		return text, mentions, 0
	}
	nameLen := len(utf16.Encode([]rune(author)))
	shift := nameLen + 1 // "\n"
	shifted := make([]Mention, len(mentions))
	for i, m := range mentions {
		m.Offset += shift
		shifted[i] = m
	}
	return author + "\n" + text, shifted, nameLen
}

// MaxAuthorNameLength caps the author_name signature (runes).
const MaxAuthorNameLength = 64

// NormalizeAuthorName makes an author_name fit one line: whitespace (newlines included) is
// collapsed and the name is cut to MaxAuthorNameLength runes. "" means unsigned.
func NormalizeAuthorName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > MaxAuthorNameLength {
		name = strings.TrimSpace(string(r[:MaxAuthorNameLength]))
	}
	return name
}

// Refusals of POST /crm/chats/{platform}/{user_id}/messages/{id}/reaction.
var (
	// ErrReactionBusiness: the Bot API's setMessageReaction has no business_connection_id,
	// so the bot cannot react on behalf of a Telegram Business account.
	ErrReactionBusiness = &CrmError{"reaction_business_unavailable", "Реакції недоступні в чатах Telegram Business (reactions are not available in Telegram Business chats)"}
	// ErrReactionNotSupported: Instagram and WhatsApp reactions are not implemented.
	ErrReactionNotSupported = &CrmError{"reaction_not_supported", "Реакції доступні лише в чатах Telegram-бота та груп"}
	// ErrReactionNotAllowed: only incoming (client or group member) messages take a reaction.
	ErrReactionNotAllowed = &CrmError{"reaction_not_allowed", "Реакцію можна поставити лише на повідомлення клієнта"}
	// ErrReactionInvalid: Telegram refused the emoji (only its standard reaction set is allowed).
	ErrReactionInvalid = &CrmError{"reaction_invalid", "Telegram не приймає цю реакцію: доступні лише стандартні емодзі реакцій Telegram"}
)
