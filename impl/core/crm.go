package core

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/bot/chat"
	"DarkCS/entity"
	"DarkCS/internal/lib/fileurl"
)

// GetActiveChats returns the list of active chats from MongoDB, enriched with user names
// and per-user unread counts based on read receipts.
func (c *Core) GetActiveChats(username string) ([]entity.ChatSummary, error) {
	named, fromSummaries, err := c.namedChats()
	if err != nil {
		return nil, err
	}
	// The named list may be the shared cache: unread is per user, so it goes on a copy.
	summaries := make([]entity.ChatSummary, len(named))
	copy(summaries, named)

	// Build read receipts map for this CRM user
	receiptMap := make(map[string]time.Time)
	if username != "" {
		receipts, err := c.repo.GetReadReceipts(username)
		if err != nil {
			c.log.Error("failed to get read receipts",
				slog.String("username", username),
				slog.String("error", err.Error()),
			)
		} else {
			for _, r := range receipts {
				receiptMap[entity.ChatKey(r.Platform, r.UserID, r.Channel)] = r.ReadAt
			}
		}
	}

	// Count unread messages per chat
	var unreadMap map[string]int
	if fromSummaries {
		unreadMap, err = c.unreadFromSummaries(summaries, receiptMap)
	} else {
		unreadMap, err = c.repo.CountUnreadPerChat(receiptMap)
	}
	if err != nil {
		c.log.Error("failed to count unread messages", slog.String("error", err.Error()))
	}
	for i := range summaries {
		s := &summaries[i]
		if unreadMap != nil {
			s.Unread = unreadMap[entity.ChatKey(s.Platform, s.UserID, s.Channel)]
		}
	}

	return summaries, nil
}

// unreadFromSummaries counts unread messages from the stored summaries: a chat without a
// read receipt counts all its incoming messages, a chat whose last incoming message is
// not after the receipt has none, and only the rest are counted in the database.
func (c *Core) unreadFromSummaries(summaries []entity.ChatSummary, receipts map[string]time.Time) (map[string]int, error) {
	unread := make(map[string]int, len(summaries))
	toCount := make(map[string]time.Time)
	for _, s := range summaries {
		key := entity.ChatKey(s.Platform, s.UserID, s.Channel)
		readAt, hasReceipt := receipts[key]
		switch {
		case !hasReceipt:
			unread[key] = s.IncomingCount
		case s.LastIncomingAt != nil && s.LastIncomingAt.After(readAt):
			toCount[key] = readAt
		}
	}
	counts, err := c.repo.CountIncomingSince(toCount)
	if err != nil {
		return unread, err
	}
	for key, n := range counts {
		unread[key] = n
	}
	return unread, nil
}

// namedChats returns the chat list with names, without unread counts, and whether it
// was read from the stored summaries. A list built from the summaries is cached until a
// summary changes or chatListTTL passes (names can change without a message).
func (c *Core) namedChats() ([]entity.ChatSummary, bool, error) {
	ready := c.repo.ChatSummariesReady()
	version := c.repo.ChatListVersion()
	if ready {
		if list, ok := c.chatList.get(version); ok {
			return list, true, nil
		}
	}

	summaries, err := c.repo.GetActiveChats()
	if err != nil {
		return nil, false, err
	}
	c.nameChats(summaries)
	if ready {
		c.chatList.put(version, summaries)
	}
	return summaries, ready, nil
}

// nameChats fills the display names, contact keys and channel names of a chat list.
func (c *Core) nameChats(summaries []entity.ChatSummary) {
	channelNames := c.businessChannelNames()
	groupTitles, topicNames := c.groupNames()
	users := c.loadChatUsers(summaries)

	for i := range summaries {
		s := &summaries[i]
		key := entity.ChatKey(s.Platform, s.UserID, s.Channel)

		if s.Platform == entity.PlatformTelegramGroup {
			// Names come from the preloaded maps instead of a lookup per chat.
			s.UserName = groupTitles[s.UserID]
			s.ContactKey = contactKey(s.Platform, s.UserID, nil)
			s.ChannelName = groupTopicName(topicNames[key], s.Channel)
			continue
		}

		user := users.user(s.Platform, s.UserID)
		if user != nil && user.UUID == "" {
			// The single lookup gives the user a uuid, which contactKey needs.
			user = c.lookupUserByPlatform(s.Platform, s.UserID)
		}
		s.UserName, s.MessengerName = c.displayNames(s.Platform, s.UserID, user, users.contact)
		s.ContactKey = contactKey(s.Platform, s.UserID, user)
		if s.Channel != "" {
			s.ChannelName = channelNames[s.Channel]
		}
	}
}

// HandleMarkRead persists a read receipt and broadcasts it via WebSocket. A Telegram
// Business chat is then also marked read in Telegram for the account, in the background.
func (c *Core) HandleMarkRead(username, platform, userID, channel string) error {
	readAt := time.Now()
	if err := c.repo.UpsertReadReceipt(username, platform, userID, channel, readAt); err != nil {
		return err
	}

	if c.wsHub != nil {
		c.wsHub.BroadcastReadReceipt(username, platform, userID, channel)
	}
	c.startBusinessReadSync(platform, userID, channel, readAt)

	return nil
}

// lookupUserByPlatform finds a user by their platform-specific ID.
func (c *Core) lookupUserByPlatform(platform, userID string) *entity.User {
	if c.authService == nil {
		return nil
	}

	var user *entity.User
	var err error

	switch platform {
	case entity.PlatformTelegram, entity.PlatformTelegramBusiness:
		// Business chats are keyed by the client's Telegram id, the same as bot chats.
		telegramId, _ := strconv.ParseInt(userID, 10, 64)
		if telegramId != 0 {
			user, err = c.authService.GetUser("", "", telegramId)
		}
	case "instagram":
		user, err = c.authService.GetUserByInstagramId(userID)
	case "whatsapp":
		// wa_id is digits without "+"; GetUser normalizes it to the stored "+digits" form.
		user, err = c.authService.GetUser("", userID, 0)
	}

	if err != nil || user == nil {
		return nil
	}
	return user
}

// enrichMessageUser populates transient UserName, MessengerName and ContactKey fields
// on a ChatMessage from the user record for WebSocket broadcasts.
func (c *Core) enrichMessageUser(msg *entity.ChatMessage) {
	c.applyMessageUser(msg, c.lookupUserByPlatform(msg.Platform, msg.UserID))
}

// applyMessageUser fills the transient display fields of msg from an already looked-up user (may be nil).
func (c *Core) applyMessageUser(msg *entity.ChatMessage, user *entity.User) {
	msg.UserName, msg.MessengerName = c.chatDisplayNames(msg.Platform, msg.UserID, user)
	msg.ContactKey = contactKey(msg.Platform, msg.UserID, user)
}

// chatDisplayNames returns the person's name and messenger handle for the CRM. Telegram
// Business clients often never registered, so their cached Telegram profile is the fallback.
func (c *Core) chatDisplayNames(platform, userID string, user *entity.User) (name, messengerName string) {
	return c.displayNames(platform, userID, user, c.businessContact)
}

// businessContact returns the cached Telegram profile of a client, or nil.
func (c *Core) businessContact(userID string) *entity.BusinessContact {
	if c.repo == nil {
		return nil
	}
	contact, err := c.repo.GetBusinessContact(userID)
	if err != nil {
		return nil
	}
	return contact
}

// displayNames is chatDisplayNames with the Business profile read through contactOf, so
// the chat list can pass the profiles it loaded in one query.
func (c *Core) displayNames(platform, userID string, user *entity.User, contactOf func(string) *entity.BusinessContact) (name, messengerName string) {
	if platform == entity.PlatformTelegramGroup {
		// A group chat is not a person: it is named after the group (authors are per message).
		return c.groupTitle(userID), ""
	}
	if user != nil {
		name = user.Name
		switch platform {
		case entity.PlatformTelegram, entity.PlatformTelegramBusiness:
			messengerName = user.TelegramUsername
		case entity.PlatformInstagram:
			messengerName = user.InstagramUsername
		case entity.PlatformWhatsApp:
			messengerName = user.Phone
		}
	}
	if platform == entity.PlatformTelegramBusiness && (name == "" || messengerName == "") {
		if contact := contactOf(userID); contact != nil {
			if name == "" {
				name = contact.Name
			}
			if messengerName == "" && contact.Username != "" {
				messengerName = "@" + contact.Username
			}
		}
	}
	return name, messengerName
}

// contactKey groups the chats of one person across platforms and channels (see
// entity.ChatSummary). Bot and business chats share the Telegram id, so they group even
// when the client never registered.
func contactKey(platform, userID string, user *entity.User) string {
	if user != nil && user.UUID != "" {
		return user.UUID
	}
	if platform == entity.PlatformTelegram || platform == entity.PlatformTelegramBusiness {
		return "tg:" + userID
	}
	// platform:user_id also covers groups: all topics of one group share it.
	return platform + ":" + userID
}

// GetChatMessages returns paginated message history from MongoDB.
// Attachment URLs are populated at read-time so clients can download files.
func (c *Core) GetChatMessages(platform, userID, channel string, limit, offset int) ([]entity.ChatMessage, error) {
	messages, err := c.repo.GetChatMessages(platform, userID, channel, limit, offset)
	if err != nil {
		return nil, err
	}
	c.signAttachments(messages)
	return messages, nil
}

// ListMessagesSince returns messages changed after the (since, afterID) cursor across
// chats (see repository ListMessagesSince), with signed attachment URLs and the chat's
// person in human-readable form (user_name, messenger_name, user_phone; the group title
// for groups): the consumer keys contacts by platform + user_id, but people match and
// read them by name, @username and phone. contact_key stays empty.
func (c *Core) ListMessagesSince(ctx context.Context, since time.Time, afterID primitive.ObjectID, platforms []string, limit int) ([]entity.ChatMessage, error) {
	messages, err := c.repo.ListMessagesSince(ctx, since, afterID, platforms, limit)
	if err != nil {
		return nil, err
	}
	c.signAttachments(messages)
	c.labelMessagePeople(messages)
	return messages, nil
}

// labelMessagePeople fills the display fields of a page of messages with one user
// lookup per chat person (a page holds many messages of few chats) and one group
// listing for the whole page.
func (c *Core) labelMessagePeople(messages []entity.ChatMessage) {
	type person struct{ name, handle, phone string }
	people := make(map[string]person)
	var titles map[string]string
	for i := range messages {
		m := &messages[i]
		if m.Platform == entity.PlatformTelegramGroup {
			if titles == nil {
				titles, _ = c.groupNames()
			}
			m.UserName = titles[m.UserID]
			continue
		}
		key := m.Platform + ":" + m.UserID
		p, ok := people[key]
		if !ok {
			user := c.lookupUserByPlatform(m.Platform, m.UserID)
			p.name, p.handle = c.chatDisplayNames(m.Platform, m.UserID, user)
			if user != nil {
				p.phone = user.Phone
			}
			people[key] = p
		}
		m.UserName, m.MessengerName, m.UserPhone = p.name, p.handle, p.phone
	}
}

// signAttachments fills short-lived download URLs on every attachment of messages.
func (c *Core) signAttachments(messages []entity.ChatMessage) {
	for i := range messages {
		for j := range messages[i].Attachments {
			messages[i].Attachments[j].URL = fileurl.SignURL(messages[i].Attachments[j].FileID.Hex(), c.signingSecret, 15*time.Minute)
		}
	}
}

// crmMessenger returns the messenger a manager reply goes through. Telegram Business
// chats are answered as the premium account of the channel, which must still be
// connected with the reply right; group chats by the bot in the channel's topic.
func (c *Core) crmMessenger(platform, userID, channel string) (chat.Messenger, error) {
	if platform == entity.PlatformTelegramGroup {
		return c.groupCrmMessenger(userID, channel)
	}
	if platform != entity.PlatformTelegramBusiness {
		messenger, ok := c.messengers[platform]
		if !ok {
			return nil, fmt.Errorf("no messenger for platform: %s", platform)
		}
		return messenger, nil
	}

	if c.businessMessenger == nil {
		return nil, fmt.Errorf("no messenger for platform: %s", platform)
	}
	ownerID, err := strconv.ParseInt(channel, 10, 64)
	if err != nil || ownerID == 0 {
		return nil, fmt.Errorf("invalid business channel %q", channel)
	}
	conn, err := c.repo.GetBusinessConnectionByOwner(ownerID)
	if err != nil {
		return nil, fmt.Errorf("get business connection: %w", err)
	}
	if conn == nil || !conn.IsEnabled || !conn.CanReply {
		return nil, entity.ErrChannelUnavailable
	}
	return c.businessMessenger(conn.ConnectionID), nil
}

// Optional messenger capabilities (implemented by the Telegram messenger). The core keeps
// to these interfaces so it does not depend on a platform package.
type (
	// textIDSender reports the Telegram ids of every message a text went out as.
	textIDSender interface {
		SendTextReturningIDs(chatID, text string) ([]int64, error)
	}
	// mentionSender sends member mentions and an optional bold author line as entities.
	mentionSender interface {
		SendTextWithMentions(chatID, text string, mentions []entity.Mention, boldLen int) (int64, error)
	}
	// fileIDSender reports the Telegram id of a sent file.
	fileIDSender interface {
		SendFileReturningID(chatID string, file chat.FileMessage) (int64, error)
	}
	// replyMessenger gives a copy of the messenger whose sends quote a Telegram message.
	replyMessenger interface {
		WithReplyTo(messageID int64) chat.Messenger
	}
)

// replyTarget loads the message a CRM reply quotes (reply_to, a chat message id) and
// checks it belongs to the addressed chat. Quoting exists on Telegram platforms only.
func (c *Core) replyTarget(platform, userID, channel, replyTo string) (*entity.ChatMessage, error) {
	if !isTelegramPlatform(platform) {
		return nil, entity.ErrReplyNotSupported
	}
	id, err := primitive.ObjectIDFromHex(replyTo)
	if err != nil {
		return nil, entity.ErrReplyTargetNotFound
	}
	target, err := c.repo.GetChatMessage(id)
	if err != nil {
		return nil, fmt.Errorf("get reply target %s: %w", replyTo, err)
	}
	if target == nil || target.Platform != platform || target.UserID != userID || target.Channel != channel {
		return nil, entity.ErrReplyTargetNotFound
	}
	return target, nil
}

// withReply returns messenger set to quote target in Telegram. A target without a
// Telegram id (stored before ids were kept, imported, a bot DM message of the client
// from before ids were stored) cannot be quoted there: the message goes out as a plain
// one and only the CRM shows the quote.
func withReply(messenger chat.Messenger, target *entity.ChatMessage) chat.Messenger {
	if target == nil || target.TgMessageID == 0 {
		return messenger
	}
	if r, ok := messenger.(replyMessenger); ok {
		return r.WithReplyTo(target.TgMessageID)
	}
	return messenger
}

// validateCrmText checks the parts of a manager text message that do not depend on
// sending: mentions (Telegram groups only, valid with and without the author line) and
// the reply target. authorName must already be normalized. Returns the reply target (nil
// without replyTo). Shared by immediate and scheduled sends.
func (c *Core) validateCrmText(platform, userID, channel, text, authorName string, mentions []entity.Mention, replyTo string) (*entity.ChatMessage, error) {
	if len(mentions) > 0 {
		if platform != entity.PlatformTelegramGroup {
			return nil, fmt.Errorf("%w: mentions are only supported in %s chats", entity.ErrInvalidMention, entity.PlatformTelegramGroup)
		}
		if err := entity.ValidateMentions(text, mentions); err != nil {
			return nil, err
		}
		full, shifted, _ := entity.SignMentions(authorName, text, mentions)
		if err := entity.ValidateMentions(full, shifted); err != nil {
			return nil, err
		}
	}
	if replyTo == "" {
		return nil, nil
	}
	return c.replyTarget(platform, userID, channel, replyTo)
}

// isTelegramPlatform reports whether manager replies on platform are Telegram messages,
// which keep their ids and can be edited and deleted through the CRM.
func isTelegramPlatform(platform string) bool {
	return platform == entity.PlatformTelegram ||
		platform == entity.PlatformTelegramBusiness ||
		platform == entity.PlatformTelegramGroup
}

// SendCrmMessage sends a message from a manager to a user via their platform and returns
// the stored message (its id is what the CRM edits and deletes by). operatorID is the CRM
// operator behind the reply (may be empty). authorName (optional) signs the message: in
// Telegram it becomes a bold first line and the text is escaped (sent literally); other
// platforms get it as a plain first line. Text is stored without the signature.
// mentions (optional, Telegram groups only) turn spans of text into member mentions; a
// message without them and without authorName is sent exactly as before.
// replyTo (optional, Telegram platforms only) is the CRM id of a message of the same chat
// to quote; the stored message gets its ReplyTo snapshot.
func (c *Core) SendCrmMessage(platform, userID, channel, text, operatorID, authorName string, mentions []entity.Mention, replyTo string) (*entity.ChatMessage, error) {
	authorName = entity.NormalizeAuthorName(authorName)
	target, err := c.validateCrmText(platform, userID, channel, text, authorName, mentions, replyTo)
	if err != nil {
		return nil, err
	}

	messenger, err := c.crmMessenger(platform, userID, channel)
	if err != nil {
		return nil, err
	}
	messenger = withReply(messenger, target)

	// For all platforms, chatID == userID. Telegram replies keep their message ids so the
	// CRM can edit/delete them and business/group ones match mirrored edits and imports.
	tg := isTelegramPlatform(platform)
	var tgIDs []int64
	switch {
	case len(mentions) > 0:
		s, ok := messenger.(mentionSender)
		if !ok {
			return nil, fmt.Errorf("%w: messenger for %s cannot send mentions", entity.ErrInvalidMention, platform)
		}
		full, shifted, boldLen := entity.SignMentions(authorName, text, mentions)
		var id int64
		if id, err = s.SendTextWithMentions(userID, full, shifted, boldLen); id != 0 {
			tgIDs = []int64{id}
		}
	default:
		out := text
		if authorName != "" {
			if tg {
				out = entity.SignedTelegramHTML(authorName, text)
			} else {
				out = entity.SignedPlainText(authorName, text)
			}
		}
		if s, ok := messenger.(textIDSender); ok && tg {
			tgIDs, err = s.SendTextReturningIDs(userID, out)
		} else {
			err = messenger.SendText(userID, out)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("send message to %s/%s: %w", platform, userID, err)
	}

	now := time.Now()
	msg := entity.ChatMessage{
		ID:         primitive.NewObjectID(),
		Platform:   platform,
		UserID:     userID,
		Channel:    channel,
		ChatID:     userID,
		Direction:  "outgoing",
		Sender:     "manager",
		Text:       text,
		AuthorName: authorName,
		CreatedAt:  now,
		UpdatedAt:  now,
		OperatorID: operatorID,
		Mentions:   mentions,
	}
	if target != nil {
		msg.ReplyTo = entity.NewReplyRef(target)
	}
	setTgIDs(&msg, tgIDs)

	if err := c.repo.SaveChatMessage(msg); err != nil {
		c.log.Error("failed to save outgoing CRM message",
			slog.String("platform", platform),
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}

	c.enrichMessageUser(&msg)
	// Broadcast to WebSocket so other managers see it
	if c.wsHub != nil {
		c.wsHub.BroadcastMessage(msg)
	}

	return &msg, nil
}

// setTgIDs stores the Telegram ids of a reply: the first in TgMessageID, all of them in
// TgMessageIDs only when there are several.
func setTgIDs(msg *entity.ChatMessage, ids []int64) {
	if len(ids) == 0 {
		return
	}
	msg.TgMessageID = ids[0]
	if len(ids) > 1 {
		msg.TgMessageIDs = ids
	}
}

// UpdateUserPlatformInfo saves a platform-specific username for the user.
func (c *Core) UpdateUserPlatformInfo(platform, userID, messengerName string) {
	if c.authService == nil || messengerName == "" {
		return
	}

	user := c.lookupUserByPlatform(platform, userID)
	if user == nil {
		return
	}

	var field string
	switch platform {
	case entity.PlatformTelegram, entity.PlatformTelegramBusiness:
		if user.TelegramUsername == messengerName {
			return
		}
		field = entity.UserFieldTelegramUsername
	case "instagram":
		if user.InstagramUsername == messengerName {
			return
		}
		field = entity.UserFieldInstagramUser
	default:
		return
	}

	if err := c.authService.UpdateUserFields(user, map[string]any{field: messengerName}); err != nil {
		c.log.Error("failed to update platform username",
			slog.String("platform", platform),
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}
}

// UploadAndSaveFile uploads a file to GridFS, saves a ChatMessage with the attachment, and broadcasts via WebSocket.
// Called by platform bots when receiving media from users.
func (c *Core) UploadAndSaveFile(platform, userID string, reader io.Reader, filename, mimeType string, size int64, caption string) error {
	return c.UploadAndSaveChatFile(entity.ChatMessage{
		Platform:  platform,
		UserID:    userID,
		ChatID:    userID,
		Direction: "incoming",
		Sender:    "user",
		Text:      caption,
	}, reader, filename, mimeType, size)
}

// UploadAndSaveChatFile uploads a file to GridFS and saves base (with the attachment
// added) as a chat message. base carries the chat key, direction, sender and caption, so
// Telegram Business can store files from either side and in its own channel.
func (c *Core) UploadAndSaveChatFile(base entity.ChatMessage, reader io.Reader, filename, mimeType string, size int64) error {
	if size > entity.MaxFileSize {
		return entity.FileTooLargeError(filename, size)
	}

	// Wrap reader with a size-limited reader to enforce the limit even when size is unknown or incorrect
	reader = io.LimitReader(reader, entity.MaxFileSize+1)

	uploader := "user"
	if base.Sender == "manager" {
		uploader = "manager"
	}
	meta := entity.FileMetadata{
		MIMEType: mimeType,
		Platform: base.Platform,
		UserID:   base.UserID,
		Uploader: uploader,
	}

	fileID, storedSize, err := c.repo.UploadFile(filename, reader, meta)
	if err != nil {
		return fmt.Errorf("upload file: %w", err)
	}

	if storedSize > entity.MaxFileSize {
		return entity.FileTooLargeError(filename, storedSize)
	}

	if size == 0 {
		size = storedSize
	}

	att := entity.Attachment{
		FileID:   fileID,
		Filename: filename,
		MIMEType: mimeType,
		Size:     size,
		URL:      fileurl.SignURL(fileID.Hex(), c.signingSecret, 15*time.Minute),
	}

	msg := base
	msg.Attachments = []entity.Attachment{att}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}

	c.SaveAndBroadcastChatMessage(msg)
	return nil
}

// UploadFile stores a file in GridFS and returns the resulting object ID and stored size.
func (c *Core) UploadFile(filename string, reader io.Reader, meta entity.FileMetadata) (primitive.ObjectID, int64, error) {
	return c.repo.UploadFile(filename, reader, meta)
}

// DownloadFile retrieves a file from GridFS by its ID.
// Returns the filename, MIME type, and a ReadCloser the caller must close.
func (c *Core) DownloadFile(fileID primitive.ObjectID) (string, string, io.ReadCloser, error) {
	filename, meta, reader, err := c.repo.DownloadFile(fileID)
	if err != nil {
		return "", "", nil, err
	}
	return filename, meta.MIMEType, reader, nil
}

// SendCrmFiles sends files from a manager to a user via their platform messenger.
// It downloads each file from GridFS, sends it via the platform, then saves a single
// ChatMessage carrying operatorID (the CRM operator behind the send; may be empty) and
// returns it. The caption, signed with authorName when given (see SendCrmMessage), goes
// with the first file only; a signature is sent even without a caption. replyTo
// (optional, Telegram platforms only) quotes a message of the chat with the first file.
func (c *Core) SendCrmFiles(platform, userID, channel, caption, operatorID, authorName string, attachments []entity.Attachment, replyTo string) (*entity.ChatMessage, error) {
	authorName = entity.NormalizeAuthorName(authorName)
	var target *entity.ChatMessage
	if replyTo != "" {
		var err error
		if target, err = c.replyTarget(platform, userID, channel, replyTo); err != nil {
			return nil, err
		}
	}
	messenger, err := c.crmMessenger(platform, userID, channel)
	if err != nil {
		return nil, err
	}
	tg := isTelegramPlatform(platform)
	// Only the first file quotes the target.
	firstMessenger := withReply(messenger, target)

	// Send caption only with the first file
	fileCaption, captionHTML := caption, false
	if authorName != "" {
		if tg {
			fileCaption, captionHTML = entity.SignedTelegramHTML(authorName, caption), true
		} else {
			fileCaption = entity.SignedPlainText(authorName, caption)
		}
	}
	var tgIDs []int64
	for i, att := range attachments {
		sender := messenger
		if i == 0 {
			sender = firstMessenger
		}
		idSender, _ := sender.(fileIDSender)
		_, meta, reader, err := c.repo.DownloadFile(att.FileID)
		if err != nil {
			return nil, fmt.Errorf("download file %s: %w", att.FileID.Hex(), err)
		}

		// Build a public file URL for platforms that send links instead of streaming bytes.
		fileURL := ""
		if c.publicURL != "" {
			fileURL = c.publicURL + "/api/v1" + fileurl.SignURL(att.FileID.Hex(), c.signingSecret, 15*time.Minute)
		}

		file := chat.FileMessage{
			Reader:      reader,
			Filename:    att.Filename,
			MIMEType:    meta.MIMEType,
			Caption:     fileCaption,
			CaptionHTML: captionHTML,
			URL:         fileURL,
		}
		var sendErr error
		if idSender != nil && tg {
			var id int64
			if id, sendErr = idSender.SendFileReturningID(userID, file); id != 0 {
				tgIDs = append(tgIDs, id)
			}
		} else {
			sendErr = sender.SendFile(userID, file)
		}
		reader.Close()

		if sendErr != nil {
			return nil, fmt.Errorf("send file to %s/%s: %w", platform, userID, sendErr)
		}

		fileCaption, captionHTML = "", false
	}

	// Populate URLs for WebSocket broadcast
	for i := range attachments {
		attachments[i].URL = fileurl.SignURL(attachments[i].FileID.Hex(), c.signingSecret, 15*time.Minute)
	}

	now := time.Now()
	msg := entity.ChatMessage{
		ID:          primitive.NewObjectID(),
		Platform:    platform,
		UserID:      userID,
		Channel:     channel,
		ChatID:      userID,
		Direction:   "outgoing",
		Sender:      "manager",
		Text:        caption,
		AuthorName:  authorName,
		Attachments: attachments,
		CreatedAt:   now,
		UpdatedAt:   now,
		OperatorID:  operatorID,
	}
	if target != nil {
		msg.ReplyTo = entity.NewReplyRef(target)
	}
	setTgIDs(&msg, tgIDs)

	if err := c.repo.SaveChatMessage(msg); err != nil {
		c.log.Error("failed to save outgoing file message",
			slog.String("platform", platform),
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}

	c.enrichMessageUser(&msg)
	if c.wsHub != nil {
		c.wsHub.BroadcastMessage(msg)
	}

	return &msg, nil
}

// SaveAndBroadcastChatMessage saves a chat message and broadcasts it via WebSocket.
// If the user has a Zoho contact ID, the message is also buffered for Zoho Functions.
func (c *Core) SaveAndBroadcastChatMessage(msg entity.ChatMessage) {
	// The repository stamps updated_at too; doing it here as well keeps the broadcast
	// copy identical to what was stored.
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = msg.CreatedAt
	}
	c.resolveReplyRef(&msg)
	if err := c.repo.SaveChatMessage(msg); err != nil {
		c.log.Error("failed to save chat message",
			slog.String("platform", msg.Platform),
			slog.String("user_id", msg.UserID),
			slog.String("error", err.Error()),
		)
	}

	var user *entity.User
	if c.wsHub != nil || c.zohoFn != nil {
		user = c.lookupUserByPlatform(msg.Platform, msg.UserID)
	}

	if c.wsHub != nil {
		c.applyMessageUser(&msg, user)
		c.wsHub.BroadcastMessage(msg)
	}

	if c.zohoFn != nil && user != nil && user.ZohoId != "" {
		c.zohoFn.BufferMessage(user.ZohoId, entity.ZohoMessageItem{
			MessageID: fmt.Sprintf("%d", time.Now().UnixMilli()),
			ChatID:    msg.ChatID,
			Content:   msg.Text,
			Sender:    msg.Sender,
		})
	}
}

// resolveReplyRef completes the quote of an incoming Telegram reply. The relay fills
// ReplyTo from Telegram's copy of the target (text, Telegram id); when the target is a
// stored message of the same chat, the quote is replaced by that message's own snapshot
// with its CRM id, so the CRM can jump to it. Unknown targets keep Telegram's text and an
// empty id. A failed lookup only loses the id.
func (c *Core) resolveReplyRef(msg *entity.ChatMessage) {
	ref := msg.ReplyTo
	if ref == nil || ref.ID != "" || ref.TgMessageID == 0 || c.repo == nil {
		return
	}
	target, err := c.repo.GetChatMessageByTgID(msg.Platform, msg.UserID, msg.Channel, ref.TgMessageID)
	if err != nil {
		c.log.Warn("failed to resolve reply target",
			slog.String("platform", msg.Platform),
			slog.String("user_id", msg.UserID),
			slog.Int64("tg_message_id", ref.TgMessageID),
			slog.String("error", err.Error()),
		)
		return
	}
	if target != nil {
		msg.ReplyTo = entity.NewReplyRef(target)
	}
}
