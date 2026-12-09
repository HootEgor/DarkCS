package repository

import (
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"

	"DarkCS/entity"
)

// Scheduled CRM messages (entity.ScheduledMessage). Every status change is a conditional
// update on the current status, so the worker and a manager editing or canceling the
// same message never both win: whoever moves it out of "pending" first does.

const scheduledMessagesCollection = "crm-scheduled-messages"

// InsertScheduledMessage stores a new scheduled message (ID set by the caller).
func (m *MongoDB) InsertScheduledMessage(msg entity.ScheduledMessage) error {
	if _, err := m.collection(scheduledMessagesCollection).InsertOne(m.ctx, msg); err != nil {
		return fmt.Errorf("mongodb insert scheduled message: %w", err)
	}
	return nil
}

// GetScheduledMessage returns a scheduled message by id, or nil when there is none.
func (m *MongoDB) GetScheduledMessage(id primitive.ObjectID) (*entity.ScheduledMessage, error) {
	var msg entity.ScheduledMessage
	if err := m.collection(scheduledMessagesCollection).FindOne(m.ctx, bson.D{{"_id", id}}).Decode(&msg); err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// ListPendingScheduledMessages returns the pending messages of one chat, soonest first.
func (m *MongoDB) ListPendingScheduledMessages(platform, userID, channel string) ([]entity.ScheduledMessage, error) {
	filter := bson.D{
		{"platform", platform},
		{"user_id", userID},
		{"channel", channel},
		{"status", entity.ScheduledPending},
	}
	cursor, err := m.collection(scheduledMessagesCollection).Find(m.ctx, filter,
		options.Find().SetSort(bson.D{{"send_at", 1}, {"_id", 1}}))
	if err != nil {
		return nil, fmt.Errorf("mongodb find scheduled messages: %w", err)
	}
	defer cursor.Close(m.ctx)
	var msgs []entity.ScheduledMessage
	if err := cursor.All(m.ctx, &msgs); err != nil {
		return nil, fmt.Errorf("mongodb decode scheduled messages: %w", err)
	}
	return msgs, nil
}

// UpdatePendingScheduledMessage replaces the text, mentions (none = removed) and send
// time of a message that is still pending and returns it as updated, or nil when it is
// no longer pending (or does not exist).
func (m *MongoDB) UpdatePendingScheduledMessage(id primitive.ObjectID, text string, mentions []entity.Mention, sendAt time.Time) (*entity.ScheduledMessage, error) {
	set := bson.D{{"text", text}, {"send_at", sendAt}, {"updated_at", time.Now().UTC()}}
	update := bson.D{}
	if len(mentions) > 0 {
		set = append(set, bson.E{Key: "mentions", Value: mentions})
	} else {
		update = append(update, bson.E{Key: "$unset", Value: bson.D{{"mentions", ""}}})
	}
	update = append(update, bson.E{Key: "$set", Value: set})
	return m.updateScheduled(bson.D{{"_id", id}, {"status", entity.ScheduledPending}}, update)
}

// CancelPendingScheduledMessage marks a pending message canceled (kept for history) and
// returns it, or nil when it is no longer pending.
func (m *MongoDB) CancelPendingScheduledMessage(id primitive.ObjectID) (*entity.ScheduledMessage, error) {
	update := bson.D{{"$set", bson.D{{"status", entity.ScheduledCanceled}, {"updated_at", time.Now().UTC()}}}}
	return m.updateScheduled(bson.D{{"_id", id}, {"status", entity.ScheduledPending}}, update)
}

// ClaimDueScheduledMessage moves the earliest pending message due at now to "sending"
// and returns it, or nil when nothing is due. The single conditional update is the lock:
// a message is claimed by one worker only.
func (m *MongoDB) ClaimDueScheduledMessage(now time.Time) (*entity.ScheduledMessage, error) {
	filter := bson.D{
		{"status", entity.ScheduledPending},
		{"send_at", bson.D{{"$lte", now}}},
	}
	update := bson.D{{"$set", bson.D{
		{"status", entity.ScheduledSending},
		{"updated_at", time.Now().UTC()},
	}}}
	var msg entity.ScheduledMessage
	err := m.collection(scheduledMessagesCollection).FindOneAndUpdate(m.ctx, filter, update,
		options.FindOneAndUpdate().
			SetSort(bson.D{{"send_at", 1}, {"_id", 1}}).
			SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// FinishScheduledMessage records the outcome of a claimed ("sending") message: status
// sent with the id of the stored chat message, or failed with the error. Returns the
// updated message, or nil when it was not "sending".
func (m *MongoDB) FinishScheduledMessage(id primitive.ObjectID, status, errText, sentMessageID string) (*entity.ScheduledMessage, error) {
	set := bson.D{{"status", status}, {"updated_at", time.Now().UTC()}}
	if errText != "" {
		set = append(set, bson.E{Key: "error", Value: errText})
	}
	if sentMessageID != "" {
		set = append(set, bson.E{Key: "sent_message_id", Value: sentMessageID})
	}
	return m.updateScheduled(bson.D{{"_id", id}, {"status", entity.ScheduledSending}}, bson.D{{"$set", set}})
}

// ResetStaleScheduledMessages puts messages left "sending" since before olderThan (the
// process died mid-send) back to pending and returns how many there were. Such a message
// may already have reached the chat; sending it again is preferred to losing it.
func (m *MongoDB) ResetStaleScheduledMessages(olderThan time.Time) (int64, error) {
	res, err := m.collection(scheduledMessagesCollection).UpdateMany(m.ctx,
		bson.D{{"status", entity.ScheduledSending}, {"updated_at", bson.D{{"$lt", olderThan}}}},
		bson.D{{"$set", bson.D{{"status", entity.ScheduledPending}, {"updated_at", time.Now().UTC()}}}},
	)
	if err != nil {
		return 0, fmt.Errorf("mongodb reset stale scheduled messages: %w", err)
	}
	return res.ModifiedCount, nil
}

// updateScheduled applies update to the message matching filter and returns it as
// updated, or nil when nothing matched.
func (m *MongoDB) updateScheduled(filter, update bson.D) (*entity.ScheduledMessage, error) {
	var msg entity.ScheduledMessage
	err := m.collection(scheduledMessagesCollection).FindOneAndUpdate(m.ctx, filter, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}
