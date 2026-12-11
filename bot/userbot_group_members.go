package bot

import (
	"io"
	"log/slog"
	"time"

	"DarkCS/entity"
	"DarkCS/internal/lib/sl"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
)

// Group member registry (see core/group_members.go). The Bot API cannot list group
// members, so the bot records everyone it sees: message authors, new_chat_members /
// left_chat_member service messages and chat_member updates. chat_member updates are only
// sent to bots that are group admins and must be listed in allowedUpdates; service
// messages are hidden by Telegram in large groups, so admin rights give the fullest list.
// Members are tracked for pending and approved groups (so the list is ready on approval),
// never for rejected ones. The methods below also serve core.GroupInspector.

// trackGroupMembers records the people a group message tells about. service reports
// whether msg is a service message: those don't count as the author writing.
func (b *UserBot) trackGroupMembers(group *entity.TelegramGroup, msg *tgbotapi.Message, service bool) {
	if group.Status == entity.GroupStatusRejected {
		return
	}
	at := time.Unix(msg.Date, 0)
	chatID := msg.Chat.Id

	// Anonymous admins and channels post as sender_chat; msg.From is then a placeholder.
	if msg.From != nil && msg.SenderChat == nil {
		u := memberUpdate(chatID, msg.From, at)
		if !service {
			u.MessageAt = &at
			u.Status = entity.GroupMemberActive // whoever writes is in the group
		}
		b.saveGroupMember(u)
	}
	for i := range msg.NewChatMembers {
		u := memberUpdate(chatID, &msg.NewChatMembers[i], at)
		u.Status, u.JoinedAt = entity.GroupMemberActive, &at
		b.saveGroupMember(u)
	}
	if msg.LeftChatMember != nil {
		u := memberUpdate(chatID, msg.LeftChatMember, at)
		u.Status, u.LeftAt = entity.GroupMemberLeft, &at
		u.Role = entity.GroupRoleMember // leaving drops admin rights
		b.saveGroupMember(u)
	}
}

// handleGroupChatMember applies a chat_member update (a member joined, left, was banned,
// promoted or restricted). Updates about the bot itself come as my_chat_member instead.
func (b *UserBot) handleGroupChatMember(_ *tgbotapi.Bot, ctx *ext.Context) error {
	if b.groups == nil {
		return nil
	}
	upd := ctx.ChatMember
	group, err := b.groups.GetTelegramGroup(upd.Chat.Id)
	if err != nil || group == nil || group.Status == entity.GroupStatusRejected {
		return err
	}
	at := time.Unix(upd.Date, 0)
	oldActive := isActiveMember(upd.OldChatMember.MergeChatMember())
	u := memberFromChatMember(upd.Chat.Id, upd.NewChatMember.MergeChatMember(), at)
	switch {
	case u.Status == entity.GroupMemberActive && !oldActive:
		u.JoinedAt = &at
	case u.Status != entity.GroupMemberActive && oldActive:
		u.LeftAt = &at
	}
	b.saveGroupMember(*u)
	return nil
}

// saveGroupMember stores one observation; the bot itself is never a listed member.
func (b *UserBot) saveGroupMember(u entity.TelegramGroupMemberUpdate) {
	if u.UserID == 0 || u.UserID == b.api.Id {
		return
	}
	if err := b.groups.SaveGroupMember(u); err != nil {
		b.log.Error("failed to save group member", slog.Int64("chat_id", u.ChatID), slog.Int64("user_id", u.UserID), sl.Err(err))
	}
}

// memberUpdate is an observation carrying only the user's profile.
func memberUpdate(chatID int64, u *tgbotapi.User, at time.Time) entity.TelegramGroupMemberUpdate {
	return entity.TelegramGroupMemberUpdate{
		ChatID:    chatID,
		UserID:    u.Id,
		FirstName: u.FirstName,
		LastName:  u.LastName,
		Username:  u.Username,
		IsBot:     u.IsBot,
		At:        at,
	}
}

// memberFromChatMember maps a Bot API chat member to role and status.
func memberFromChatMember(chatID int64, m tgbotapi.MergedChatMember, at time.Time) *entity.TelegramGroupMemberUpdate {
	u := memberUpdate(chatID, &m.User, at)
	u.Role, u.Status = entity.GroupRoleMember, entity.GroupMemberActive
	switch m.Status {
	case "creator":
		u.Role, u.IsOwner, u.CustomTitle = entity.GroupRoleAdmin, true, m.CustomTitle
	case "administrator":
		u.Role, u.CustomTitle = entity.GroupRoleAdmin, m.CustomTitle
	case "restricted":
		if !m.IsMember {
			u.Status = entity.GroupMemberLeft
		}
	case "left":
		u.Status = entity.GroupMemberLeft
	case "kicked":
		u.Status = entity.GroupMemberKicked
	}
	return &u
}

// GroupAdmins returns the current admins of a group (getChatAdministrators), bots included
// except this one.
func (b *UserBot) GroupAdmins(chatID int64) ([]entity.TelegramGroupMemberUpdate, error) {
	admins, err := b.api.GetChatAdministrators(chatID, nil)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	result := make([]entity.TelegramGroupMemberUpdate, 0, len(admins))
	for _, a := range admins {
		u := memberFromChatMember(chatID, a.MergeChatMember(), now)
		if u.UserID != b.api.Id {
			result = append(result, *u)
		}
	}
	return result, nil
}

// BotIsGroupAdmin reports whether this bot is an administrator of the group (getChatMember).
func (b *UserBot) BotIsGroupAdmin(chatID int64) (bool, error) {
	m, err := b.api.GetChatMember(chatID, b.api.Id, nil)
	if err != nil {
		return false, err
	}
	return isAdminMember(m.MergeChatMember()), nil
}

// GroupMemberCount returns the number of members of a group (getChatMemberCount).
func (b *UserBot) GroupMemberCount(chatID int64) (int64, error) {
	return b.api.GetChatMemberCount(chatID, nil)
}

// GroupMember returns a member's current role and status (getChatMember).
func (b *UserBot) GroupMember(chatID, userID int64) (*entity.TelegramGroupMemberUpdate, error) {
	m, err := b.api.GetChatMember(chatID, userID, nil)
	if err != nil {
		return nil, err
	}
	return memberFromChatMember(chatID, m.MergeChatMember(), time.Now()), nil
}

// UserPhoto returns the user's current profile photo: the smallest size at least 160 px
// wide (enough for an avatar), else the largest. Empty ids mean no (visible) photo.
func (b *UserBot) UserPhoto(userID int64) (fileID, uniqueID string, err error) {
	photos, err := b.api.GetUserProfilePhotos(userID, &tgbotapi.GetUserProfilePhotosOpts{Limit: 1})
	if err != nil {
		return "", "", err
	}
	if photos == nil || len(photos.Photos) == 0 || len(photos.Photos[0]) == 0 {
		return "", "", nil
	}
	sizes := photos.Photos[0] // ordered from smallest to largest
	pick := sizes[len(sizes)-1]
	for _, s := range sizes {
		if s.Width >= 160 {
			pick = s
			break
		}
	}
	return pick.FileId, pick.FileUniqueId, nil
}

// DownloadTelegramFile streams a Telegram file server side; the file URL contains the bot
// token, so it must never reach a client.
func (b *UserBot) DownloadTelegramFile(fileID string) (io.ReadCloser, string, int64, error) {
	return b.downloadFile(fileID)
}
