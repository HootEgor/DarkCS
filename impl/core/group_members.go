package core

import (
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/entity"
	"DarkCS/internal/lib/fileurl"
	"DarkCS/internal/lib/safego"
	"DarkCS/internal/lib/sl"
)

// Telegram group members. The Bot API has no "list members" call, so the CRM member list
// is a registry: the bot records message authors, joins/leaves and chat_member updates as
// they happen (bot/userbot_group_members.go), and admins plus the total member count are
// pulled from Telegram when the list is opened and the last pull is stale.

// GroupInspector queries Telegram about group members; implemented by bot.UserBot.
type GroupInspector interface {
	GroupAdmins(chatID int64) ([]entity.TelegramGroupMemberUpdate, error)
	GroupMemberCount(chatID int64) (int64, error)
	// GroupMember returns the member's current state, nil when Telegram doesn't know them.
	GroupMember(chatID, userID int64) (*entity.TelegramGroupMemberUpdate, error)
	// UserPhoto returns the current profile photo (empty ids when there is none).
	UserPhoto(userID int64) (fileID, uniqueID string, err error)
	DownloadTelegramFile(fileID string) (body io.ReadCloser, mimeType string, size int64, err error)
}

const (
	// membersSyncInterval limits Telegram calls for admins/count to one per group per interval.
	membersSyncInterval = 10 * time.Minute
	// memberPhotoCheckInterval limits profile photo checks per member.
	memberPhotoCheckInterval = 24 * time.Hour
	// memberPhotoURLTTL is longer than for chat files: a member list stays open a while.
	memberPhotoURLTTL = time.Hour
	// maxMemberPhotoSize guards GridFS against an unexpectedly large avatar.
	maxMemberPhotoSize = 5 << 20
)

// SaveGroupMember records one observation of a group member (from the user bot).
func (c *Core) SaveGroupMember(u entity.TelegramGroupMemberUpdate) error {
	if u.At.IsZero() {
		u.At = time.Now()
	}
	return c.repo.UpsertGroupMember(u)
}

// ListGroupMembers returns the known members of a group with its total member count,
// refreshing admins and the count from Telegram first when they are stale. A failed
// refresh is logged and the stored data is served.
func (c *Core) ListGroupMembers(chatID int64, includeLeft bool) (*entity.TelegramGroupMembers, error) {
	g, err := c.repo.GetTelegramGroup(chatID)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, entity.ErrGroupNotFound
	}
	if c.membersSyncDue(g) {
		if synced, err := c.syncGroupMembers(g); err != nil {
			c.log.Warn("failed to sync group members from telegram", slog.Int64("chat_id", chatID), sl.Err(err))
		} else if synced != nil {
			g = synced
		}
	}

	members, err := c.repo.ListGroupMembers(chatID, includeLeft)
	if err != nil {
		return nil, err
	}
	result := &entity.TelegramGroupMembers{
		ChatID:     chatID,
		TotalCount: g.MemberCount,
		SyncedAt:   g.MembersSyncedAt,
		Members:    members,
	}
	if result.Members == nil {
		result.Members = []entity.TelegramGroupMember{}
	}
	for i := range result.Members {
		m := &result.Members[i]
		if m.Status == entity.GroupMemberActive {
			result.KnownCount++
		}
		c.signMemberPhoto(m)
	}
	return result, nil
}

// membersSyncDue reports whether admins and the member count should be pulled from
// Telegram: only while the bot is in the group, at most once per membersSyncInterval.
func (c *Core) membersSyncDue(g *entity.TelegramGroup) bool {
	if c.groupInspector == nil || g.Status == entity.GroupStatusLeft || g.Status == entity.GroupStatusRejected {
		return false
	}
	return g.MembersSyncedAt == nil || time.Since(*g.MembersSyncedAt) > membersSyncInterval
}

// syncGroupMembers stores the group's current admins and member count and returns the
// updated group.
func (c *Core) syncGroupMembers(g *entity.TelegramGroup) (*entity.TelegramGroup, error) {
	admins, err := c.groupInspector.GroupAdmins(g.ChatID)
	if err != nil {
		return nil, fmt.Errorf("get chat administrators: %w", err)
	}
	count, err := c.groupInspector.GroupMemberCount(g.ChatID)
	if err != nil {
		// The admins are still worth storing; the count stays as it was.
		c.log.Warn("failed to get group member count", slog.Int64("chat_id", g.ChatID), sl.Err(err))
		count = 0
	}
	now := time.Now()
	for i := range admins {
		admins[i].ChatID = g.ChatID
		admins[i].At = now
	}
	if err := c.repo.SyncGroupAdmins(g.ChatID, admins, count, now); err != nil {
		return nil, err
	}
	c.refreshBotAdmin(g)
	return c.repo.GetTelegramGroup(g.ChatID)
}

// botAdminChecker asks Telegram whether the bot is a group's admin; implemented by
// bot.UserBot, optional on a GroupInspector.
type botAdminChecker interface {
	BotIsGroupAdmin(chatID int64) (bool, error)
}

// refreshBotAdmin stores whether the bot is the group's admin (needed for participant
// reactions) and reports whether the check succeeded. Failures are only logged.
func (c *Core) refreshBotAdmin(g *entity.TelegramGroup) (isAdmin, ok bool) {
	checker, has := c.groupInspector.(botAdminChecker)
	if !has {
		return false, false
	}
	isAdmin, err := checker.BotIsGroupAdmin(g.ChatID)
	if err != nil {
		c.log.Warn("failed to check bot admin rights", slog.Int64("chat_id", g.ChatID), sl.Err(err))
		return false, false
	}
	if g.BotIsAdmin == nil || *g.BotIsAdmin != isAdmin {
		if err := c.repo.SetTelegramGroupBotAdmin(g.ChatID, isAdmin); err != nil {
			c.log.Warn("failed to store bot admin rights", slog.Int64("chat_id", g.ChatID), sl.Err(err))
			return isAdmin, true
		}
		c.broadcastGroupByID(g.ChatID)
	}
	return isAdmin, true
}

// StartGroupBotAdminCheck checks in the background, once at startup, whether the bot is an
// admin of every approved group, so groups registered before the bot_is_admin field get it
// without waiting for a member-list sync. Only the totals are logged (no group names).
func (c *Core) StartGroupBotAdminCheck() {
	if c.groupInspector == nil || c.repo == nil {
		return
	}
	safego.Go(c.log, "group bot admin check", func() {
		groups, err := c.repo.ListTelegramGroups(entity.GroupStatusApproved)
		if err != nil {
			c.log.Error("group bot admin check: list groups", sl.Err(err))
			return
		}
		admin, notAdmin, unknown := 0, 0, 0
		for i := range groups {
			isAdmin, ok := c.refreshBotAdmin(&groups[i])
			switch {
			case !ok:
				unknown++
			case isAdmin:
				admin++
			default:
				notAdmin++
			}
		}
		c.log.Info("group bot admin check: participant reactions arrive only where the bot is admin",
			slog.Int("approved_groups", len(groups)),
			slog.Int("bot_admin", admin),
			slog.Int("bot_not_admin", notAdmin),
			slog.Int("unknown", unknown),
		)
	})
}

// GetGroupMember returns a member's profile: the stored member refreshed from Telegram
// (role/status via getChatMember, photo at most daily), with a signed photo URL and the
// CRM contact key. Telegram errors are logged and the stored data is served.
func (c *Core) GetGroupMember(chatID, userID int64) (*entity.TelegramGroupMember, error) {
	g, err := c.repo.GetTelegramGroup(chatID)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, entity.ErrGroupNotFound
	}
	m, err := c.repo.GetGroupMember(chatID, userID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, entity.ErrGroupMemberNotFound
	}

	botInGroup := g.Status != entity.GroupStatusLeft && g.Status != entity.GroupStatusRejected
	if c.groupInspector != nil && botInGroup {
		c.refreshGroupMember(chatID, userID)
		if photoDue(m) {
			c.refreshMemberPhoto(m)
		}
		if fresh, err := c.repo.GetGroupMember(chatID, userID); err == nil && fresh != nil {
			m = fresh
		}
	}

	c.signMemberPhoto(m)
	if !m.IsBot {
		id := strconv.FormatInt(userID, 10)
		m.ContactKey = contactKey(entity.PlatformTelegram, id, c.lookupUserByPlatform(entity.PlatformTelegram, id))
	}
	return m, nil
}

// refreshGroupMember stores the member's current role/status from getChatMember.
func (c *Core) refreshGroupMember(chatID, userID int64) {
	u, err := c.groupInspector.GroupMember(chatID, userID)
	if err != nil {
		c.log.Debug("failed to get group member from telegram", slog.Int64("chat_id", chatID), slog.Int64("user_id", userID), sl.Err(err))
		return
	}
	if u == nil {
		return
	}
	u.ChatID, u.At = chatID, time.Now()
	if err := c.repo.UpsertGroupMember(*u); err != nil {
		c.log.Error("failed to save group member", slog.Int64("chat_id", chatID), slog.Int64("user_id", userID), sl.Err(err))
	}
}

func photoDue(m *entity.TelegramGroupMember) bool {
	return m.PhotoCheckedAt == nil || time.Since(*m.PhotoCheckedAt) > memberPhotoCheckInterval
}

// refreshMemberPhoto copies the member's current profile photo to GridFS when it changed
// (Telegram's file_unique_id differs) and drops the replaced copy.
func (c *Core) refreshMemberPhoto(m *entity.TelegramGroupMember) {
	log := c.log.With(slog.Int64("chat_id", m.ChatID), slog.Int64("user_id", m.UserID))
	fileID, uniqueID, err := c.groupInspector.UserPhoto(m.UserID)
	if err != nil {
		log.Debug("failed to get user profile photo", sl.Err(err))
		return
	}
	now := time.Now()
	if uniqueID == m.PhotoUniqueID {
		if err := c.repo.SetGroupMemberPhoto(m.ChatID, m.UserID, m.PhotoFileID, m.PhotoUniqueID, now); err != nil {
			log.Error("failed to save member photo check", sl.Err(err))
		}
		return
	}

	var stored primitive.ObjectID
	if fileID != "" {
		stored, err = c.storeMemberPhoto(m, fileID)
		if err != nil {
			log.Warn("failed to store member profile photo", sl.Err(err))
			return
		}
	}
	if err := c.repo.SetGroupMemberPhoto(m.ChatID, m.UserID, stored, uniqueID, now); err != nil {
		log.Error("failed to save member photo", sl.Err(err))
		return
	}
	if !m.PhotoFileID.IsZero() {
		if err := c.repo.DeleteFile(m.PhotoFileID); err != nil {
			log.Warn("failed to delete replaced member photo", sl.Err(err))
		}
	}
}

// storeMemberPhoto downloads a Telegram photo (server side: the URL holds the bot token)
// into GridFS.
func (c *Core) storeMemberPhoto(m *entity.TelegramGroupMember, fileID string) (primitive.ObjectID, error) {
	body, mimeType, size, err := c.groupInspector.DownloadTelegramFile(fileID)
	if err != nil {
		return primitive.NilObjectID, err
	}
	defer body.Close()
	if size > maxMemberPhotoSize {
		return primitive.NilObjectID, fmt.Errorf("photo too large: %d bytes", size)
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = "image/jpeg" // Telegram profile photos are JPEG
	}
	id, stored, err := c.repo.UploadFile(
		fmt.Sprintf("tg-avatar-%d.jpg", m.UserID),
		io.LimitReader(body, maxMemberPhotoSize+1),
		entity.FileMetadata{
			MIMEType: mimeType,
			Platform: entity.PlatformTelegramGroup,
			UserID:   strconv.FormatInt(m.ChatID, 10),
			Uploader: "telegram",
		},
	)
	if err != nil {
		return primitive.NilObjectID, err
	}
	if stored > maxMemberPhotoSize {
		_ = c.repo.DeleteFile(id)
		return primitive.NilObjectID, fmt.Errorf("photo too large: %d bytes", stored)
	}
	return id, nil
}

// signMemberPhoto fills the member's photo URL (a signed /crm/files link) when a copy exists.
func (c *Core) signMemberPhoto(m *entity.TelegramGroupMember) {
	if !m.PhotoFileID.IsZero() {
		m.PhotoURL = fileurl.SignURL(m.PhotoFileID.Hex(), c.signingSecret, memberPhotoURLTTL)
	}
}
