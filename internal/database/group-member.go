package repository

import (
	"DarkCS/entity"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// groupMembersCollection is the registry of Telegram group members the bot knows of
// (entity.TelegramGroupMember), one document per (chat_id, user_id).
const groupMembersCollection = "tg-group-members"

// UpsertGroupMember applies one observation of a member. Profile fields are always
// refreshed; role, status and dates only when the observation carries them. A new member
// defaults to an active plain member. last_message_at only moves forward ($max), so a
// late-processed update never rolls it back.
func (m *MongoDB) UpsertGroupMember(u entity.TelegramGroupMemberUpdate) error {
	set := bson.D{
		{"first_name", u.FirstName},
		{"last_name", u.LastName},
		{"username", u.Username},
		{"is_bot", u.IsBot},
		{"updated_at", u.At},
	}
	setOnInsert := bson.D{{"first_seen_at", u.At}}
	var unset bson.D

	if u.Role != "" {
		set = append(set, bson.E{Key: "role", Value: u.Role}, bson.E{Key: "is_owner", Value: u.IsOwner})
		if u.CustomTitle != "" {
			set = append(set, bson.E{Key: "custom_title", Value: u.CustomTitle})
		} else {
			unset = append(unset, bson.E{Key: "custom_title", Value: ""})
		}
	} else {
		setOnInsert = append(setOnInsert, bson.E{Key: "role", Value: entity.GroupRoleMember})
	}
	if u.Status != "" {
		set = append(set, bson.E{Key: "status", Value: u.Status})
	} else {
		setOnInsert = append(setOnInsert, bson.E{Key: "status", Value: entity.GroupMemberActive})
	}
	if u.JoinedAt != nil {
		set = append(set, bson.E{Key: "joined_at", Value: *u.JoinedAt})
		unset = append(unset, bson.E{Key: "left_at", Value: ""})
	}
	if u.LeftAt != nil {
		set = append(set, bson.E{Key: "left_at", Value: *u.LeftAt})
	}

	update := bson.D{{"$set", set}, {"$setOnInsert", setOnInsert}}
	if len(unset) > 0 {
		update = append(update, bson.E{Key: "$unset", Value: unset})
	}
	if u.MessageAt != nil {
		update = append(update, bson.E{Key: "$max", Value: bson.D{{"last_message_at", *u.MessageAt}}})
	}

	_, err := m.collection(groupMembersCollection).UpdateOne(m.ctx,
		bson.D{{"chat_id", u.ChatID}, {"user_id", u.UserID}},
		update,
		options.Update().SetUpsert(true),
	)
	if err != nil {
		return fmt.Errorf("mongodb upsert group member: %w", err)
	}
	return nil
}

// SyncGroupAdmins stores the current admins of a group (getChatAdministrators) and demotes
// stored admins missing from the list, then records the member count and sync time on the
// group. An empty admins list is never applied (it would demote everyone on a bad reply).
func (m *MongoDB) SyncGroupAdmins(chatID int64, admins []entity.TelegramGroupMemberUpdate, memberCount int64, at time.Time) error {
	if len(admins) > 0 {
		ids := make(bson.A, 0, len(admins))
		for _, a := range admins {
			if err := m.UpsertGroupMember(a); err != nil {
				return err
			}
			ids = append(ids, a.UserID)
		}
		_, err := m.collection(groupMembersCollection).UpdateMany(m.ctx,
			bson.D{{"chat_id", chatID}, {"role", entity.GroupRoleAdmin}, {"user_id", bson.D{{"$nin", ids}}}},
			bson.D{
				{"$set", bson.D{{"role", entity.GroupRoleMember}, {"is_owner", false}, {"updated_at", at}}},
				{"$unset", bson.D{{"custom_title", ""}}},
			},
		)
		if err != nil {
			return fmt.Errorf("mongodb demote group admins: %w", err)
		}
	}
	fields := bson.D{{"members_synced_at", at}}
	if memberCount > 0 {
		fields = append(fields, bson.E{Key: "member_count", Value: memberCount})
	}
	return m.updateTelegramGroup(chatID, fields)
}

// ListGroupMembers returns the known members of a group: admins first, then by the latest
// message. Members who left or were banned are only included with includeLeft.
func (m *MongoDB) ListGroupMembers(chatID int64, includeLeft bool) ([]entity.TelegramGroupMember, error) {
	filter := bson.D{{"chat_id", chatID}}
	if !includeLeft {
		filter = append(filter, bson.E{Key: "status", Value: entity.GroupMemberActive})
	}
	// "admin" sorts before "member"; a descending date puts members who never wrote last.
	cursor, err := m.collection(groupMembersCollection).Find(m.ctx, filter,
		options.Find().SetSort(bson.D{{"role", 1}, {"last_message_at", -1}, {"first_name", 1}}))
	if err != nil {
		return nil, fmt.Errorf("mongodb find group members: %w", err)
	}
	var members []entity.TelegramGroupMember
	if err = cursor.All(m.ctx, &members); err != nil {
		return nil, fmt.Errorf("mongodb decode group members: %w", err)
	}
	return members, nil
}

// GetGroupMember returns one member, or nil when the bot never saw them in the group.
func (m *MongoDB) GetGroupMember(chatID, userID int64) (*entity.TelegramGroupMember, error) {
	var member entity.TelegramGroupMember
	err := m.collection(groupMembersCollection).FindOne(m.ctx,
		bson.D{{"chat_id", chatID}, {"user_id", userID}}).Decode(&member)
	if err != nil {
		return nil, m.findError(err)
	}
	return &member, nil
}

// SetGroupMemberPhoto records the member's profile photo copy in GridFS (a zero fileID and
// empty uniqueID mean the user has no photo) and when it was checked.
func (m *MongoDB) SetGroupMemberPhoto(chatID, userID int64, fileID primitive.ObjectID, uniqueID string, checkedAt time.Time) error {
	update := bson.D{{"$set", bson.D{{"photo_checked_at", checkedAt}}}}
	if fileID.IsZero() {
		update = append(update, bson.E{Key: "$unset", Value: bson.D{{"photo_file_id", ""}, {"photo_unique_id", ""}}})
	} else {
		update[0].Value = append(update[0].Value.(bson.D),
			bson.E{Key: "photo_file_id", Value: fileID},
			bson.E{Key: "photo_unique_id", Value: uniqueID},
		)
	}
	_, err := m.collection(groupMembersCollection).UpdateOne(m.ctx,
		bson.D{{"chat_id", chatID}, {"user_id", userID}}, update)
	if err != nil {
		return fmt.Errorf("mongodb set group member photo: %w", err)
	}
	return nil
}
