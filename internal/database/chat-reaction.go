package repository

import (
	"DarkCS/entity"
	"fmt"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// Reactions of chat participants mirrored from Telegram (message_reaction and
// message_reaction_count updates).
//
// These updates deliberately leave updated_at alone: the change feed of
// ListMessagesSince is keyed on it, and the dialog analysis of the B2B CRM reads that
// feed. A reaction must not re-deliver a message there (the analysis would re-queue an
// edited message for classification), so the CRM learns about reactions only from the
// chat history and the message_reaction WebSocket event.

// tgMessageFilter matches a stored message of a chat by its Telegram id, in any channel:
// reaction updates carry no forum topic, and a Telegram id is unique within the chat. A
// CRM reply sent as several Telegram messages is matched by any of its parts.
func tgMessageFilter(platform, userID string, tgMessageID int64) bson.D {
	return bson.D{
		{"platform", platform},
		{"user_id", userID},
		{"$or", bson.A{
			bson.D{{"tg_message_id", tgMessageID}},
			bson.D{{"tg_message_ids", tgMessageID}},
		}},
	}
}

// participantReactionsUpdate builds the update pipeline that replaces one reactor's
// reactions (the user, or the actor chat of an anonymous reaction) with the new list and
// drops the field when nothing is left. It sets no other field, updated_at included.
// The new entries go in through $literal so no stored text is read as an expression.
func participantReactionsUpdate(actorUserID, actorChatID int64, reactions []entity.ParticipantReaction) mongo.Pipeline {
	field, id := "$$r.user_id", actorUserID
	if actorUserID == 0 {
		field, id = "$$r.actor_chat_id", actorChatID
	}
	if reactions == nil {
		reactions = []entity.ParticipantReaction{}
	}
	others := bson.D{{"$filter", bson.D{
		{"input", bson.D{{"$ifNull", bson.A{"$participant_reactions", bson.A{}}}}},
		{"as", "r"},
		{"cond", bson.D{{"$ne", bson.A{bson.D{{"$ifNull", bson.A{field, int64(0)}}}, id}}}},
	}}}
	return mongo.Pipeline{
		{{"$set", bson.D{{"participant_reactions", bson.D{{"$concatArrays", bson.A{
			others,
			bson.D{{"$literal", reactions}},
		}}}}}}},
		{{"$set", bson.D{{"participant_reactions", bson.D{{"$cond", bson.A{
			bson.D{{"$eq", bson.A{bson.D{{"$size", "$participant_reactions"}}, 0}}},
			"$$REMOVE",
			"$participant_reactions",
		}}}}}}},
	}
}

// reactionCountsUpdate replaces the anonymous reaction totals (none = field removed),
// leaving every other field, updated_at included, as it is.
func reactionCountsUpdate(counts []entity.ReactionCount) bson.D {
	if len(counts) == 0 {
		return bson.D{{"$unset", bson.D{{"reaction_counts", ""}}}}
	}
	return bson.D{{"$set", bson.D{{"reaction_counts", counts}}}}
}

// SetParticipantReactions stores one reactor's current reactions on the message of a
// chat with the Telegram id and returns it as updated, or nil when no such message is
// stored (a message from before the relay, or from a chat that is not relayed).
func (m *MongoDB) SetParticipantReactions(u entity.ParticipantReactionUpdate) (*entity.ChatMessage, error) {
	if u.ActorUserID == 0 && u.ActorChatID == 0 {
		return nil, fmt.Errorf("reaction update without a reactor")
	}
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOneAndUpdate(m.ctx,
		tgMessageFilter(u.Platform, u.UserID, u.TgMessageID),
		participantReactionsUpdate(u.ActorUserID, u.ActorChatID, u.Reactions),
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// SetReactionCounts stores the anonymous reaction totals of a message and returns it as
// updated, or nil when no such message is stored.
func (m *MongoDB) SetReactionCounts(platform, userID string, tgMessageID int64, counts []entity.ReactionCount) (*entity.ChatMessage, error) {
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOneAndUpdate(m.ctx,
		tgMessageFilter(platform, userID, tgMessageID),
		reactionCountsUpdate(counts),
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}
