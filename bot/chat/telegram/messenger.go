package telegram

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"DarkCS/bot/chat"
	"DarkCS/entity"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
)

// TelegramAPI defines the Telegram bot methods needed by the messenger.
// This avoids importing the concrete bot type and prevents circular imports.
type TelegramAPI interface {
	SendMessage(chatId int64, text string, opts *tgbotapi.SendMessageOpts) (*tgbotapi.Message, error)
	SendDocument(chatId int64, document tgbotapi.InputFileOrString, opts *tgbotapi.SendDocumentOpts) (*tgbotapi.Message, error)
	SendVideo(chatId int64, video tgbotapi.InputFileOrString, opts *tgbotapi.SendVideoOpts) (*tgbotapi.Message, error)
	EditMessageText(text string, opts *tgbotapi.EditMessageTextOpts) (*tgbotapi.Message, bool, error)
	EditMessageCaption(opts *tgbotapi.EditMessageCaptionOpts) (*tgbotapi.Message, bool, error)
	DeleteMessage(chatId int64, messageId int64, opts *tgbotapi.DeleteMessageOpts) (bool, error)
	DeleteMessages(chatId int64, messageIds []int64, opts *tgbotapi.DeleteMessagesOpts) (bool, error)
	DeleteBusinessMessages(businessConnectionId string, messageIds []int64, opts *tgbotapi.DeleteBusinessMessagesOpts) (bool, error)
	SendChatAction(chatId int64, action string, opts *tgbotapi.SendChatActionOpts) (bool, error)
	GetFile(fileId string, opts *tgbotapi.GetFileOpts) (*tgbotapi.File, error)
}

// Messenger implements chat.Messenger for Telegram using native keyboards.
type Messenger struct {
	api TelegramAPI
	// businessConnectionID, when set, sends every message on behalf of a connected
	// Telegram Business account instead of from the bot itself.
	businessConnectionID string
	// threadID, when > 1, posts every message into that forum topic of a group. The
	// General topic (1) and plain groups take no thread id.
	threadID int64
	// replyToID, when set, makes text, mention and file sends quote that Telegram message
	// (CRM replies with reply_to). Only messengers made by WithReplyTo carry it.
	replyToID int64
}

// NewMessenger creates a new Telegram Messenger.
func NewMessenger(api TelegramAPI) *Messenger {
	return &Messenger{api: api}
}

// NewBusinessMessenger creates a Messenger that writes as the Telegram Business account
// of the given connection (used by the CRM to reply in premium account chats).
func NewBusinessMessenger(api TelegramAPI, businessConnectionID string) *Messenger {
	return &Messenger{api: api, businessConnectionID: businessConnectionID}
}

// NewGroupMessenger creates a Messenger that posts into a forum topic of a group (used by
// the CRM to reply in group chats). threadID 0 or entity.GeneralTopicID means no topic.
func NewGroupMessenger(api TelegramAPI, threadID int64) *Messenger {
	return &Messenger{api: api, threadID: threadID}
}

// WithReplyTo returns a copy of the messenger whose sends reply to (quote) the Telegram
// message messageID in the same chat; 0 returns a copy that does not reply. A long text
// split into several messages quotes only in its first part. Telegram still sends the
// message when the target is gone (allow_sending_without_reply), except in forum topics,
// where Telegram ignores that flag.
func (m *Messenger) WithReplyTo(messageID int64) chat.Messenger {
	cp := *m
	cp.replyToID = messageID
	return &cp
}

// replyParameters returns the reply parameters of the next send, or nil.
func (m *Messenger) replyParameters() *tgbotapi.ReplyParameters {
	if m.replyToID == 0 {
		return nil
	}
	return &tgbotapi.ReplyParameters{MessageId: m.replyToID, AllowSendingWithoutReply: true}
}

// topicID returns the message_thread_id to send with; 0 omits it.
func (m *Messenger) topicID() int64 {
	if m.threadID > 1 {
		return m.threadID
	}
	return 0
}

// SendVideo uploads a video to Telegram and optionally protects it from forwarding.
// If cachedFileID is non-empty, the previously uploaded file is resent without re-uploading.
// publicURL is ignored on Telegram; the stream r or the cached file_id is used instead.
func (m *Messenger) SendVideo(chatID string, r io.Reader, cachedFileID, publicURL, filename string, protected bool) (string, error) {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return "", err
	}

	var inputFile tgbotapi.InputFileOrString
	if cachedFileID != "" && r == nil {
		inputFile = tgbotapi.InputFileByID(cachedFileID)
	} else {
		inputFile = tgbotapi.InputFileByReader(filename, r)
	}

	msg, err := m.api.SendVideo(id, inputFile, &tgbotapi.SendVideoOpts{
		BusinessConnectionId: m.businessConnectionID,
		MessageThreadId:      m.topicID(),
		ProtectContent:       protected,
		RequestOpts:          uploadRequestOpts,
	})
	if err != nil {
		return "", err
	}
	if msg.Video != nil {
		return msg.Video.FileId, nil
	}
	return "", nil
}

func (m *Messenger) SendFile(chatID string, file chat.FileMessage) error {
	_, err := m.SendFileReturningID(chatID, file)
	return err
}

// SendFileReturningID is SendFile that also returns the Telegram id of the sent message,
// so a CRM file reply can later be deleted or have its caption edited.
func (m *Messenger) SendFileReturningID(chatID string, file chat.FileMessage) (int64, error) {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return 0, err
	}
	opts := &tgbotapi.SendDocumentOpts{
		BusinessConnectionId: m.businessConnectionID,
		MessageThreadId:      m.topicID(),
		Caption:              file.Caption,
		ProtectContent:       file.Protected,
		ReplyParameters:      m.replyParameters(),
		RequestOpts:          uploadRequestOpts,
	}
	if file.CaptionHTML {
		opts.ParseMode = "HTML"
	}
	doc := tgbotapi.InputFileByReader(file.Filename, file.Reader)
	sent, err := m.api.SendDocument(id, doc, opts)
	if err != nil || sent == nil {
		return 0, err
	}
	return sent.MessageId, nil
}

// SendText sends text with HTML parse mode, so callers may use markup such as the ТТН
// tracking link. Text is split at the 4096-character limit. Arbitrary text (AI answers,
// names) can contain "<" or "&" that Telegram rejects as invalid HTML, so on a parse
// error the chunk is resent as plain text instead of being lost.
func (m *Messenger) SendText(chatID, text string) error {
	_, err := m.SendTextReturningID(chatID, text)
	return err
}

// SendTextReturningID is SendText that also returns the Telegram id of the first sent
// message, so Telegram Business replies can be matched to later edits and deletions.
func (m *Messenger) SendTextReturningID(chatID, text string) (int64, error) {
	ids, err := m.SendTextReturningIDs(chatID, text)
	if len(ids) == 0 {
		return 0, err
	}
	return ids[0], err
}

// SendTextReturningIDs is SendText that returns the Telegram ids of every chunk sent, so
// a CRM reply split into several messages can be deleted whole. On error the ids of the
// chunks already sent are returned with it.
func (m *Messenger) SendTextReturningIDs(chatID, text string) ([]int64, error) {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return nil, err
	}
	var ids []int64
	sender := m
	for _, chunk := range chat.SplitText(text, chat.TelegramTextLimit) {
		var sent *tgbotapi.Message
		sent, err = m.api.SendMessage(id, chunk, sender.messageOpts(&tgbotapi.SendMessageOpts{ParseMode: "HTML"}))
		if isParseError(err) {
			sent, err = m.api.SendMessage(id, chunk, sender.messageOpts(nil))
		}
		if err != nil {
			return ids, err
		}
		if sent != nil {
			ids = append(ids, sent.MessageId)
		}
		if sender.replyToID != 0 {
			// Only the first part of a split text quotes the target.
			cp := *sender
			cp.replyToID = 0
			sender = &cp
		}
	}
	return ids, nil
}

// SendTextWithMentions sends one plain-text message whose mentions become Telegram
// entities: text_mention (by user id, works for members without a username) or mention
// (an "@username" span). Entities and parse_mode are mutually exclusive, so no HTML here.
// Callers validate mentions first (entity.ValidateMentions), which also keeps the text
// within one message. boldLen > 0 makes the first boldLen UTF-16 units bold: the author
// signature line (entity.SignMentions).
func (m *Messenger) SendTextWithMentions(chatID, text string, mentions []entity.Mention, boldLen int) (int64, error) {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return 0, err
	}
	sent, err := m.api.SendMessage(id, text, m.messageOpts(&tgbotapi.SendMessageOpts{Entities: textEntities(mentions, boldLen)}))
	if err != nil {
		return 0, err
	}
	if sent == nil {
		return 0, nil
	}
	return sent.MessageId, nil
}

// textEntities converts CRM mentions (UTF-16 offsets, as Telegram counts) to entities,
// preceded by a bold entity over the first boldLen units when boldLen > 0.
func textEntities(mentions []entity.Mention, boldLen int) []tgbotapi.MessageEntity {
	entities := make([]tgbotapi.MessageEntity, 0, len(mentions)+1)
	if boldLen > 0 {
		entities = append(entities, tgbotapi.MessageEntity{Type: "bold", Offset: 0, Length: int64(boldLen)})
	}
	for _, mn := range mentions {
		e := tgbotapi.MessageEntity{Type: "mention", Offset: int64(mn.Offset), Length: int64(mn.Length)}
		if mn.UserID > 0 {
			e.Type = "text_mention"
			e.User = &tgbotapi.User{Id: mn.UserID}
		}
		entities = append(entities, e)
	}
	return entities
}

// messageOpts adds the business connection, forum topic and reply target to SendMessage
// options (nil allowed).
func (m *Messenger) messageOpts(opts *tgbotapi.SendMessageOpts) *tgbotapi.SendMessageOpts {
	if m.businessConnectionID == "" && m.topicID() == 0 && m.replyToID == 0 {
		return opts
	}
	if opts == nil {
		opts = &tgbotapi.SendMessageOpts{}
	}
	opts.BusinessConnectionId = m.businessConnectionID
	opts.MessageThreadId = m.topicID()
	opts.ReplyParameters = m.replyParameters()
	return opts
}

// uploadRequestOpts lifts gotgbot's default 5 s request timeout for media uploads: it
// covers the whole multipart request, including streaming the file from Google Drive,
// so any video that takes longer than 5 s to transfer used to fail.
var uploadRequestOpts = &tgbotapi.RequestOpts{Timeout: 10 * time.Minute}

// isParseError reports whether Telegram rejected the message's HTML markup.
func isParseError(err error) bool {
	var tgErr *tgbotapi.TelegramError
	return errors.As(err, &tgErr) && strings.Contains(tgErr.Description, "can't parse entities")
}

func (m *Messenger) SendMenu(chatID, text string, rows [][]chat.MenuButton) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}

	keyboard := make([][]tgbotapi.KeyboardButton, len(rows))
	for i, row := range rows {
		keyboard[i] = make([]tgbotapi.KeyboardButton, len(row))
		for j, btn := range row {
			keyboard[i][j] = tgbotapi.KeyboardButton{Text: btn.Text}
		}
	}

	_, err = m.api.SendMessage(id, text, m.messageOpts(&tgbotapi.SendMessageOpts{
		ReplyMarkup: tgbotapi.ReplyKeyboardMarkup{
			Keyboard:       keyboard,
			ResizeKeyboard: true,
		},
	}))
	return err
}

func (m *Messenger) SendInlineOptions(chatID, text string, buttons []chat.InlineButton) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}

	inlineButtons := make([]tgbotapi.InlineKeyboardButton, len(buttons))
	for i, btn := range buttons {
		inlineButtons[i] = tgbotapi.InlineKeyboardButton{
			Text:         btn.Text,
			CallbackData: btn.Data,
		}
	}

	_, err = m.api.SendMessage(id, text, m.messageOpts(&tgbotapi.SendMessageOpts{
		ReplyMarkup: tgbotapi.InlineKeyboardMarkup{
			InlineKeyboard: [][]tgbotapi.InlineKeyboardButton{inlineButtons},
		},
	}))
	return err
}

func (m *Messenger) SendInlineGrid(chatID, text string, rows [][]chat.InlineButton) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}

	keyboard := make([][]tgbotapi.InlineKeyboardButton, len(rows))
	for i, row := range rows {
		keyboard[i] = make([]tgbotapi.InlineKeyboardButton, len(row))
		for j, btn := range row {
			keyboard[i][j] = tgbotapi.InlineKeyboardButton{
				Text:         btn.Text,
				CallbackData: btn.Data,
			}
		}
	}

	_, err = m.api.SendMessage(id, text, m.messageOpts(&tgbotapi.SendMessageOpts{
		ReplyMarkup: tgbotapi.InlineKeyboardMarkup{
			InlineKeyboard: keyboard,
		},
	}))
	return err
}

func (m *Messenger) EditInlineGrid(chatID, messageID, text string, rows [][]chat.InlineButton) error {
	chatInt, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	msgInt, err := strconv.ParseInt(messageID, 10, 64)
	if err != nil {
		return err
	}

	keyboard := make([][]tgbotapi.InlineKeyboardButton, len(rows))
	for i, row := range rows {
		keyboard[i] = make([]tgbotapi.InlineKeyboardButton, len(row))
		for j, btn := range row {
			keyboard[i][j] = tgbotapi.InlineKeyboardButton{
				Text:         btn.Text,
				CallbackData: btn.Data,
			}
		}
	}

	_, _, err = m.api.EditMessageText(text, &tgbotapi.EditMessageTextOpts{
		BusinessConnectionId: m.businessConnectionID,
		ChatId:               chatInt,
		MessageId:            msgInt,
		ReplyMarkup: tgbotapi.InlineKeyboardMarkup{
			InlineKeyboard: keyboard,
		},
	})
	return err
}

func (m *Messenger) SendContactRequest(chatID, text, buttonText string) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}

	_, err = m.api.SendMessage(id, text, m.messageOpts(&tgbotapi.SendMessageOpts{
		ReplyMarkup: tgbotapi.ReplyKeyboardMarkup{
			Keyboard: [][]tgbotapi.KeyboardButton{
				{{Text: buttonText, RequestContact: true}},
			},
			ResizeKeyboard:  true,
			OneTimeKeyboard: true,
		},
	}))
	return err
}

func (m *Messenger) SendTyping(chatID string) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	_, err = m.api.SendChatAction(id, "typing", m.chatActionOpts())
	return err
}

func (m *Messenger) SendUploadAction(chatID string) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return err
	}
	_, err = m.api.SendChatAction(id, "upload_video", m.chatActionOpts())
	return err
}

// chatActionOpts returns nil for the bot itself, keeping the existing call shape.
func (m *Messenger) chatActionOpts() *tgbotapi.SendChatActionOpts {
	if m.businessConnectionID == "" && m.topicID() == 0 {
		return nil
	}
	return &tgbotapi.SendChatActionOpts{BusinessConnectionId: m.businessConnectionID, MessageThreadId: m.topicID()}
}
