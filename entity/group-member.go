package entity

import (
	"errors"
	"fmt"
	"time"
	"unicode/utf16"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// ErrGroupMemberNotFound is returned for the profile of a user the bot never saw in the group.
var ErrGroupMemberNotFound = errors.New("group member not found")

// Group member roles and statuses. The Bot API reports creator/administrator/member/
// restricted/left/kicked; the CRM only needs who is an admin and who is still in the group.
const (
	GroupRoleAdmin  = "admin"
	GroupRoleMember = "member"

	GroupMemberActive = "member" // in the group (restricted members too)
	GroupMemberLeft   = "left"
	GroupMemberKicked = "kicked" // banned
)

// TelegramGroupMember is one person the bot knows in a group. The Bot API cannot list the
// members of a group, so the registry holds the admins (getChatAdministrators) and everyone
// the bot has seen: message authors, joins/leaves and chat_member updates. Keyed by
// (chat_id, user_id).
type TelegramGroupMember struct {
	ChatID      int64  `json:"chat_id" bson:"chat_id"`
	UserID      int64  `json:"user_id" bson:"user_id"`
	FirstName   string `json:"first_name" bson:"first_name"`
	LastName    string `json:"last_name,omitempty" bson:"last_name,omitempty"`
	Username    string `json:"username,omitempty" bson:"username,omitempty"`
	IsBot       bool   `json:"is_bot,omitempty" bson:"is_bot,omitempty"`
	Role        string `json:"role" bson:"role"` // GroupRoleAdmin | GroupRoleMember
	IsOwner     bool   `json:"is_owner,omitempty" bson:"is_owner,omitempty"`
	CustomTitle string `json:"custom_title,omitempty" bson:"custom_title,omitempty"`
	Status      string `json:"status" bson:"status"` // GroupMemberActive | GroupMemberLeft | GroupMemberKicked

	LastMessageAt *time.Time `json:"last_message_at,omitempty" bson:"last_message_at,omitempty"`
	JoinedAt      *time.Time `json:"joined_at,omitempty" bson:"joined_at,omitempty"`
	LeftAt        *time.Time `json:"left_at,omitempty" bson:"left_at,omitempty"`
	FirstSeenAt   time.Time  `json:"first_seen_at" bson:"first_seen_at"`
	UpdatedAt     time.Time  `json:"updated_at" bson:"updated_at"`

	// The profile photo is copied to GridFS (keyed by Telegram's file_unique_id, so an
	// unchanged photo is not downloaded again) and served via a signed /crm/files URL: a
	// Telegram file URL would expose the bot token.
	PhotoFileID    primitive.ObjectID `json:"-" bson:"photo_file_id,omitempty"`
	PhotoUniqueID  string             `json:"-" bson:"photo_unique_id,omitempty"`
	PhotoCheckedAt *time.Time         `json:"-" bson:"photo_checked_at,omitempty"`
	PhotoURL       string             `json:"photo_url,omitempty" bson:"-"`

	// ContactKey links the member to a CRM contact the same way as direct chats do: the
	// registered user's UUID, else "tg:<user_id>". Profile endpoint only.
	ContactKey string `json:"contact_key,omitempty" bson:"-"`
}

// TelegramGroupMemberUpdate is what one observation tells about a member. Empty Role/
// Status and nil times keep the stored values; profile fields are always overwritten.
type TelegramGroupMemberUpdate struct {
	ChatID      int64
	UserID      int64
	FirstName   string
	LastName    string
	Username    string
	IsBot       bool
	Role        string
	IsOwner     bool
	CustomTitle string // only applied together with Role
	Status      string
	MessageAt   *time.Time // a message was written at this time
	JoinedAt    *time.Time
	LeftAt      *time.Time
	At          time.Time
}

// TelegramGroupMembers is the member list of a group. TotalCount is the real number of
// members from getChatMemberCount (0 = unknown yet); the list only has those the bot knows.
type TelegramGroupMembers struct {
	ChatID     int64                 `json:"chat_id"`
	TotalCount int64                 `json:"total_count"`
	KnownCount int                   `json:"known_count"` // members of the list still in the group
	SyncedAt   *time.Time            `json:"synced_at,omitempty"`
	Members    []TelegramGroupMember `json:"members"`
}

// Mention is a mention in a CRM reply to a Telegram group. Offset and Length are in
// UTF-16 code units (JavaScript string indices), as Telegram counts them. With UserID it
// is sent as a text_mention (clickable name, works for members without a username);
// without it the span must be an "@username" and is sent as a mention entity.
type Mention struct {
	Offset int   `json:"offset" bson:"offset"`
	Length int   `json:"length" bson:"length"`
	UserID int64 `json:"user_id,omitempty" bson:"user_id,omitempty"`
}

// ErrInvalidMention: the mentions of a CRM reply don't fit its text. Safe to show.
var ErrInvalidMention = errors.New("invalid mention")

// Limits of a message with mentions. Such a message is sent in one piece (entities can't be
// split across Telegram's 4096-character chunks).
const (
	MaxMentions          = 50
	MaxMentionTextLength = 4096
)

// ValidateMentions checks that mentions lie inside text, do not overlap, are sorted and
// that username mentions cover an "@username". It returns a wrapped ErrInvalidMention.
func ValidateMentions(text string, mentions []Mention) error {
	if len(mentions) == 0 {
		return nil
	}
	if len(mentions) > MaxMentions {
		return fmt.Errorf("%w: more than %d mentions", ErrInvalidMention, MaxMentions)
	}
	units := utf16.Encode([]rune(text))
	if len(units) > MaxMentionTextLength {
		return fmt.Errorf("%w: text with mentions is longer than %d characters", ErrInvalidMention, MaxMentionTextLength)
	}
	end := 0
	for i, m := range mentions {
		if m.Offset < end || m.Length <= 0 || m.Offset+m.Length > len(units) {
			return fmt.Errorf("%w: mention %d is out of the text, overlaps or is not sorted by offset", ErrInvalidMention, i)
		}
		if m.UserID < 0 {
			return fmt.Errorf("%w: mention %d has an invalid user_id", ErrInvalidMention, i)
		}
		if m.UserID == 0 && !isUsernameMention(units[m.Offset:m.Offset+m.Length]) {
			return fmt.Errorf("%w: mention %d without user_id must be an @username", ErrInvalidMention, i)
		}
		end = m.Offset + m.Length
	}
	return nil
}

// isUsernameMention reports whether s is "@" plus a Telegram username (5-32 of [A-Za-z0-9_]).
func isUsernameMention(s []uint16) bool {
	if len(s) < 6 || len(s) > 33 || s[0] != '@' {
		return false
	}
	for _, c := range s[1:] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
