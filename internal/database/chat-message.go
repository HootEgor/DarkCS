package repository

import (
	"DarkCS/entity"
	"context"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// channelFilter matches one chat channel. The default channel is stored as a missing
// field (omitempty), which also covers every document written before channels existed.
func channelFilter(channel string) bson.E {
	if channel == "" {
		return bson.E{Key: "channel", Value: bson.D{{"$exists", false}}}
	}
	return bson.E{Key: "channel", Value: channel}
}

// keepsFullHistory reports whether a platform is exempt from message trimming:
// Telegram Business and group chats are human B2B conversations (business chats may also
// hold imported history), so managers need all of it.
func keepsFullHistory(platform string) bool {
	return platform == entity.PlatformTelegramBusiness || platform == entity.PlatformTelegramGroup
}

// stampInserted makes updated_at equal created_at on insert (filling created_at when a
// caller left it zero), so the change cursor of ListMessagesSince starts at the message's
// own time. Done here rather than at every construction site so no insert path can miss it.
func stampInserted(msg *entity.ChatMessage) {
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = msg.CreatedAt
	}
}

// SaveChatMessage inserts a chat message and trims the chat to 100 messages
// (except for platforms that keep their full history).
func (m *MongoDB) SaveChatMessage(msg entity.ChatMessage) error {
	connection, err := m.connect()
	if err != nil {
		return err
	}
	defer m.disconnect(connection)

	collection := connection.Database(m.database).Collection(chatMessagesCollection)

	stampInserted(&msg)
	_, err = collection.InsertOne(m.ctx, msg)
	if err != nil {
		return fmt.Errorf("mongodb insert chat message: %w", err)
	}

	if keepsFullHistory(msg.Platform) {
		m.addToChatSummary(msg)
		return nil
	}
	// Trimming may remove incoming messages, so the summary is recomputed after it.
	defer m.refreshChatSummary(msg.Platform, msg.UserID, msg.Channel)

	// Trim to 100 messages per chat
	filter := bson.D{{"platform", msg.Platform}, {"user_id", msg.UserID}, channelFilter(msg.Channel)}
	count, err := collection.CountDocuments(m.ctx, filter)
	if err != nil {
		return fmt.Errorf("mongodb count chat messages: %w", err)
	}

	if count > 100 {
		// Find the 100th newest message's created_at
		opts := options.FindOne().SetSort(bson.D{{"created_at", -1}}).SetSkip(99)
		var cutoff entity.ChatMessage
		err = collection.FindOne(m.ctx, filter, opts).Decode(&cutoff)
		if err != nil {
			return fmt.Errorf("mongodb find cutoff message: %w", err)
		}

		// Delete all older messages for this user
		deleteFilter := bson.D{
			{"platform", msg.Platform},
			{"user_id", msg.UserID},
			channelFilter(msg.Channel),
			{"created_at", bson.D{{"$lt", cutoff.CreatedAt}}},
		}
		_, err = collection.DeleteMany(m.ctx, deleteFilter)
		if err != nil {
			return fmt.Errorf("mongodb trim chat messages: %w", err)
		}
	}

	return nil
}

// GetChatMessages returns messages of one chat, paginated (newest first).
func (m *MongoDB) GetChatMessages(platform, userID, channel string, limit, offset int) ([]entity.ChatMessage, error) {
	connection, err := m.connect()
	if err != nil {
		return nil, err
	}
	defer m.disconnect(connection)

	collection := connection.Database(m.database).Collection(chatMessagesCollection)

	filter := bson.D{{"platform", platform}, {"user_id", userID}, channelFilter(channel)}
	opts := options.Find().
		SetSort(bson.D{{"created_at", -1}}).
		SetLimit(int64(limit)).
		SetSkip(int64(offset))

	cursor, err := collection.Find(m.ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("mongodb find chat messages: %w", err)
	}
	defer cursor.Close(m.ctx)

	var messages []entity.ChatMessage
	if err = cursor.All(m.ctx, &messages); err != nil {
		return nil, fmt.Errorf("mongodb decode chat messages: %w", err)
	}

	return messages, nil
}

// ListMessagesSince returns messages changed after the (since, afterID) cursor, oldest
// change first, for incremental pulls by an external CRM. A message is "changed" when
// its updated_at moved: insert, edit, soft delete or group migration. Soft-deleted
// messages are included on purpose so the consumer sees deletions. The cursor is
// updated_at > since, or updated_at == since with _id > afterID when afterID is set;
// without afterID an equal updated_at is excluded, so the caller must pass both values
// of the previous page's last row to not skip same-instant rows. An empty platforms
// slice means every platform.
func (m *MongoDB) ListMessagesSince(ctx context.Context, since time.Time, afterID primitive.ObjectID, platforms []string, limit int) ([]entity.ChatMessage, error) {
	var cursorFilter bson.D
	if afterID.IsZero() {
		cursorFilter = bson.D{{"updated_at", bson.D{{"$gt", since}}}}
	} else {
		cursorFilter = bson.D{{"$or", bson.A{
			bson.D{{"updated_at", bson.D{{"$gt", since}}}},
			bson.D{{"updated_at", since}, {"_id", bson.D{{"$gt", afterID}}}},
		}}}
	}
	filter := cursorFilter
	if len(platforms) > 0 {
		in := make(bson.A, len(platforms))
		for i, p := range platforms {
			in[i] = p
		}
		filter = bson.D{{"$and", bson.A{cursorFilter, bson.D{{"platform", bson.D{{"$in", in}}}}}}}
	}

	// The sort matches the {updated_at: 1, _id: 1} index so the cursor is a range scan.
	opts := options.Find().
		SetSort(bson.D{{"updated_at", 1}, {"_id", 1}}).
		SetLimit(int64(limit))

	cursor, err := m.collection(chatMessagesCollection).Find(ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("mongodb find messages since: %w", err)
	}
	defer cursor.Close(ctx)

	var messages []entity.ChatMessage
	if err = cursor.All(ctx, &messages); err != nil {
		return nil, fmt.Errorf("mongodb decode messages since: %w", err)
	}
	return messages, nil
}

// GetActiveChats returns chat summaries with last message info (without unread counts).
func (m *MongoDB) GetActiveChats() ([]entity.ChatSummary, error) {
	// The stored summaries are one document per chat; the aggregation below reads every
	// message and only serves until the startup rebuild has filled them.
	if m.ChatSummariesReady() {
		return m.listChatSummaries()
	}

	connection, err := m.connect()
	if err != nil {
		return nil, err
	}
	defer m.disconnect(connection)

	collection := connection.Database(m.database).Collection(chatMessagesCollection)

	pipeline := mongo.Pipeline{
		// Sort by created_at descending so $first gives the latest message
		{{Key: "$sort", Value: bson.D{{"created_at", -1}}}},
		// Group by (platform, user_id, channel) to get last message per chat
		{{Key: "$group", Value: bson.D{
			{"_id", bson.D{{"platform", "$platform"}, {"user_id", "$user_id"}, {"channel", "$channel"}}},
			{"last_message", bson.D{{"$first", "$text"}}},
			{"last_time", bson.D{{"$first", "$created_at"}}},
		}}},
		// Sort by last_time descending
		{{Key: "$sort", Value: bson.D{{"last_time", -1}}}},
		// Reshape output
		{{Key: "$project", Value: bson.D{
			{"_id", 0},
			{"platform", "$_id.platform"},
			{"user_id", "$_id.user_id"},
			{"channel", "$_id.channel"},
			{"last_message", 1},
			{"last_time", 1},
		}}},
	}

	// allowDiskUse: the $group can exceed the 100 MB in-memory stage limit on large histories.
	cursor, err := collection.Aggregate(m.ctx, pipeline, options.Aggregate().SetAllowDiskUse(true))
	if err != nil {
		return nil, fmt.Errorf("mongodb aggregate active chats: %w", err)
	}
	defer cursor.Close(m.ctx)

	var summaries []entity.ChatSummary
	if err = cursor.All(m.ctx, &summaries); err != nil {
		return nil, fmt.Errorf("mongodb decode chat summaries: %w", err)
	}

	return summaries, nil
}

// CountUnreadPerChat counts incoming messages after readAt for each chat (keys are
// entity.ChatKey values; chats without a receipt count every incoming message).
//
// Counting happens in MongoDB with two aggregations that only return counts: totals for
// every chat, then counts after readAt for the chats that have a receipt. The previous
// version pushed every incoming message timestamp into memory.
func (m *MongoDB) CountUnreadPerChat(receipts map[string]time.Time) (map[string]int, error) {
	collection := m.collection(chatMessagesCollection)

	type chatCount struct {
		ID struct {
			Platform string `bson:"platform"`
			UserID   string `bson:"user_id"`
			Channel  string `bson:"channel"`
		} `bson:"_id"`
		Count int `bson:"count"`
	}
	countBy := func(match bson.D) ([]chatCount, error) {
		pipeline := mongo.Pipeline{
			{{Key: "$match", Value: match}},
			{{Key: "$group", Value: bson.D{
				{"_id", bson.D{{"platform", "$platform"}, {"user_id", "$user_id"}, {"channel", "$channel"}}},
				{"count", bson.D{{"$sum", 1}}},
			}}},
		}
		cursor, err := collection.Aggregate(m.ctx, pipeline)
		if err != nil {
			return nil, err
		}
		var counts []chatCount
		if err = cursor.All(m.ctx, &counts); err != nil {
			return nil, err
		}
		return counts, nil
	}

	totals, err := countBy(bson.D{{"direction", "incoming"}})
	if err != nil {
		return nil, fmt.Errorf("mongodb aggregate unread totals: %w", err)
	}

	result := make(map[string]int, len(totals))
	for _, c := range totals {
		key := entity.ChatKey(c.ID.Platform, c.ID.UserID, c.ID.Channel)
		if _, hasReceipt := receipts[key]; !hasReceipt {
			result[key] = c.Count
		}
	}
	if len(receipts) == 0 {
		return result, nil
	}

	// Chats with a receipt: unread starts at 0 and only messages after readAt count.
	var or bson.A
	for key, readAt := range receipts {
		parts := strings.SplitN(key, ":", 3)
		if len(parts) < 2 {
			continue
		}
		channel := ""
		if len(parts) == 3 {
			channel = parts[2]
		}
		result[key] = 0
		or = append(or, bson.D{
			{"platform", parts[0]},
			{"user_id", parts[1]},
			channelFilter(channel),
			{"created_at", bson.D{{"$gt", readAt}}},
		})
	}
	if len(or) == 0 {
		return result, nil
	}
	afterRead, err := countBy(bson.D{{"direction", "incoming"}, {"$or", or}})
	if err != nil {
		return nil, fmt.Errorf("mongodb aggregate unread after read: %w", err)
	}
	for _, c := range afterRead {
		result[entity.ChatKey(c.ID.Platform, c.ID.UserID, c.ID.Channel)] = c.Count
	}

	return result, nil
}

// UpsertReadReceipt upserts a read receipt for a CRM user/chat combination.
func (m *MongoDB) UpsertReadReceipt(username, platform, userID, channel string, readAt time.Time) error {
	connection, err := m.connect()
	if err != nil {
		return err
	}
	defer m.disconnect(connection)

	collection := connection.Database(m.database).Collection(readReceiptsCollection)

	filter := bson.D{
		{"username", username},
		{"platform", platform},
		{"user_id", userID},
		channelFilter(channel),
	}
	update := bson.D{{"$set", bson.D{{"read_at", readAt}}}}
	opts := options.Update().SetUpsert(true)

	_, err = collection.UpdateOne(m.ctx, filter, update, opts)
	if err != nil {
		return fmt.Errorf("mongodb upsert read receipt: %w", err)
	}

	return nil
}

// GetReadReceipts returns all read receipts for a CRM username.
func (m *MongoDB) GetReadReceipts(username string) ([]entity.ChatReadReceipt, error) {
	connection, err := m.connect()
	if err != nil {
		return nil, err
	}
	defer m.disconnect(connection)

	collection := connection.Database(m.database).Collection(readReceiptsCollection)

	filter := bson.D{{"username", username}}
	cursor, err := collection.Find(m.ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("mongodb find read receipts: %w", err)
	}
	defer cursor.Close(m.ctx)

	var receipts []entity.ChatReadReceipt
	if err = cursor.All(m.ctx, &receipts); err != nil {
		return nil, fmt.Errorf("mongodb decode read receipts: %w", err)
	}

	return receipts, nil
}

// GetChatMessage returns a stored chat message by id, or nil when there is none.
func (m *MongoDB) GetChatMessage(id primitive.ObjectID) (*entity.ChatMessage, error) {
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOne(m.ctx, bson.D{{"_id", id}}).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// EditCrmChatMessage records a manager's edit made through the CRM: the new text and
// mentions, original_text (kept from the first edit), previous_text (the text replaced
// now), edited_at/edited_by and updated_at. Deleted messages are not changed. Returns the
// updated message, or nil when no live message has the id.
func (m *MongoDB) EditCrmChatMessage(id primitive.ObjectID, text string, mentions []entity.Mention, operatorID string, editedAt time.Time) (*entity.ChatMessage, error) {
	// A pipeline update so original_text is only set once; $literal keeps user text and
	// mention documents from being read as expressions.
	var mentionsValue any = "$$REMOVE"
	if len(mentions) > 0 {
		mentionsValue = bson.D{{"$literal", mentions}}
	}
	var editedBy any = "$$REMOVE"
	if operatorID != "" {
		editedBy = operatorID
	}
	update := mongo.Pipeline{{{Key: "$set", Value: bson.D{
		{"original_text", bson.D{{"$ifNull", bson.A{"$original_text", "$text"}}}},
		{"previous_text", "$text"},
		{"text", bson.D{{"$literal", text}}},
		{"mentions", mentionsValue},
		{"edited_at", editedAt},
		{"edited_by", editedBy},
		{"updated_at", time.Now().UTC()},
	}}}}
	filter := bson.D{{"_id", id}, {"deleted_at", bson.D{{"$exists", false}}}}
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOneAndUpdate(m.ctx, filter, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	// The edited message may be the chat's last one, whose text the chat list shows.
	m.refreshChatSummary(msg.Platform, msg.UserID, msg.Channel)
	return &msg, nil
}

// MarkChatMessageDeleted soft-deletes one message deleted through the CRM: text and
// attachments stay for history, deleted_at/deleted_by mark it. Returns the updated
// message, or nil when no live message has the id.
func (m *MongoDB) MarkChatMessageDeleted(id primitive.ObjectID, operatorID string, deletedAt time.Time) (*entity.ChatMessage, error) {
	set := bson.D{{"deleted_at", deletedAt}, {"updated_at", time.Now().UTC()}}
	if operatorID != "" {
		set = append(set, bson.E{Key: "deleted_by", Value: operatorID})
	}
	filter := bson.D{{"_id", id}, {"deleted_at", bson.D{{"$exists", false}}}}
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOneAndUpdate(m.ctx, filter, bson.D{{"$set", set}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// GetChatMessageByTgID returns the stored message of a chat with the Telegram id, also
// matching any part of a CRM reply sent as several Telegram messages, or nil when there
// is none. Incoming Telegram replies are matched to their targets with it.
func (m *MongoDB) GetChatMessageByTgID(platform, userID, channel string, tgMessageID int64) (*entity.ChatMessage, error) {
	filter := bson.D{
		{"platform", platform},
		{"user_id", userID},
		channelFilter(channel),
		{"$or", bson.A{
			bson.D{{"tg_message_id", tgMessageID}},
			bson.D{{"tg_message_ids", tgMessageID}},
		}},
	}
	var msg entity.ChatMessage
	if err := m.collection(chatMessagesCollection).FindOne(m.ctx, filter).Decode(&msg); err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// SetChatMessageReactions replaces our reactions on a message (none = removed) and
// returns it as updated, or nil when there is no message with the id.
func (m *MongoDB) SetChatMessageReactions(id primitive.ObjectID, reactions []entity.Reaction) (*entity.ChatMessage, error) {
	now := time.Now().UTC()
	update := bson.D{{"$set", bson.D{{"reactions", reactions}, {"updated_at", now}}}}
	if len(reactions) == 0 {
		update = bson.D{{"$set", bson.D{{"updated_at", now}}}, {"$unset", bson.D{{"reactions", ""}}}}
	}
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOneAndUpdate(m.ctx, bson.D{{"_id", id}}, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&msg)
	if err != nil {
		return nil, m.findError(err)
	}
	return &msg, nil
}

// LatestIncomingTgMessageID returns the Telegram id of the newest incoming message of a
// chat created at or before `before`, or 0 when there is none with a Telegram id.
func (m *MongoDB) LatestIncomingTgMessageID(platform, userID, channel string, before time.Time) (int64, error) {
	filter := bson.D{
		{"platform", platform},
		{"user_id", userID},
		channelFilter(channel),
		{"direction", "incoming"},
		{"tg_message_id", bson.D{{"$gt", 0}}},
		{"created_at", bson.D{{"$lte", before}}},
	}
	var msg entity.ChatMessage
	err := m.collection(chatMessagesCollection).FindOne(m.ctx, filter,
		options.FindOne().SetSort(bson.D{{"created_at", -1}}),
	).Decode(&msg)
	if err != nil {
		return 0, m.findError(err) // nil when there is no such message
	}
	return msg.TgMessageID, nil
}
