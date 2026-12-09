package repository

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"DarkCS/entity"
)

// chatSummariesCollection keeps one document per chat (platform, user_id, channel): the
// last message, its time, the time of the last incoming message and the number of
// incoming messages. The CRM chat list reads it instead of grouping the whole message
// history on every request. Every write of chat-messages that can change these values
// refreshes the chat's document; RebuildChatSummaries recomputes all of them at startup.
const chatSummariesCollection = "crm-chat-summaries"

// chatSummaryDoc is the stored summary. Channel is always present ("" for the default
// channel) so the unique index sees one key per chat.
type chatSummaryDoc struct {
	Platform       string     `bson:"platform"`
	UserID         string     `bson:"user_id"`
	Channel        string     `bson:"channel"`
	LastMessage    string     `bson:"last_message"`
	LastTime       time.Time  `bson:"last_time"`
	LastIncomingAt *time.Time `bson:"last_incoming_at,omitempty"`
	IncomingCount  int        `bson:"incoming_count"`
	UpdatedAt      time.Time  `bson:"updated_at"`
}

func summaryKeyFilter(platform, userID, channel string) bson.D {
	return bson.D{{"platform", platform}, {"user_id", userID}, {"channel", channel}}
}

// ChatSummariesReady reports whether the stored summaries are complete, i.e. the startup
// rebuild has finished. Until then the chat list uses the aggregation over all messages.
func (m *MongoDB) ChatSummariesReady() bool {
	return m.summariesReady.Load()
}

// ChatListVersion changes whenever a chat summary changes, so a cached chat list can
// tell it is stale.
func (m *MongoDB) ChatListVersion() int64 {
	return m.summaryVersion.Load()
}

// refreshChatSummary recomputes the summary of one chat from its messages, or removes it
// when the chat has none. Failures are logged: the message write itself has succeeded.
func (m *MongoDB) refreshChatSummary(platform, userID, channel string) {
	if err := m.recomputeChatSummary(platform, userID, channel); err != nil && m.log != nil {
		m.log.Error("chat summary refresh failed",
			slog.String("platform", platform),
			slog.String("user_id", userID),
			slog.String("channel", channel),
			slog.String("error", err.Error()),
		)
	}
	m.summaryVersion.Add(1)
}

func (m *MongoDB) recomputeChatSummary(platform, userID, channel string) error {
	messages := m.collection(chatMessagesCollection)
	summaries := m.collection(chatSummariesCollection)
	chat := bson.D{{"platform", platform}, {"user_id", userID}, channelFilter(channel)}
	newest := options.FindOne().SetSort(bson.D{{"created_at", -1}})

	var last entity.ChatMessage
	err := messages.FindOne(m.ctx, chat, newest.SetProjection(bson.D{{"text", 1}, {"created_at", 1}})).Decode(&last)
	if errors.Is(err, mongo.ErrNoDocuments) {
		_, err = summaries.DeleteOne(m.ctx, summaryKeyFilter(platform, userID, channel))
		return err
	}
	if err != nil {
		return fmt.Errorf("find last message: %w", err)
	}

	incoming := append(append(bson.D{}, chat...), bson.E{Key: "direction", Value: "incoming"})
	doc := chatSummaryDoc{
		Platform:    platform,
		UserID:      userID,
		Channel:     channel,
		LastMessage: last.Text,
		LastTime:    last.CreatedAt,
		UpdatedAt:   time.Now().UTC(),
	}
	var lastIn entity.ChatMessage
	err = messages.FindOne(m.ctx, incoming,
		options.FindOne().SetSort(bson.D{{"created_at", -1}}).SetProjection(bson.D{{"created_at", 1}}),
	).Decode(&lastIn)
	switch {
	case err == nil:
		t := lastIn.CreatedAt
		doc.LastIncomingAt = &t
	case !errors.Is(err, mongo.ErrNoDocuments):
		return fmt.Errorf("find last incoming message: %w", err)
	}
	count, err := messages.CountDocuments(m.ctx, incoming)
	if err != nil {
		return fmt.Errorf("count incoming messages: %w", err)
	}
	doc.IncomingCount = int(count)

	_, err = summaries.ReplaceOne(m.ctx, summaryKeyFilter(platform, userID, channel), doc,
		options.Replace().SetUpsert(true))
	return err
}

// addToChatSummary folds one newly inserted message into its chat's summary without
// reading the chat's history: the last message moves only when the new one is not older,
// and an incoming message adds one to the count. Used for chats that keep their full
// history (groups, Business), whose summary a recount would make expensive; trimmed
// chats are recomputed instead, since trimming removes messages.
func (m *MongoDB) addToChatSummary(msg entity.ChatMessage) {
	isIncoming := msg.Direction == "incoming"
	epoch := time.Unix(0, 0).UTC()
	newer := bson.D{{"$gte", bson.A{msg.CreatedAt, bson.D{{"$ifNull", bson.A{"$last_time", epoch}}}}}}
	set := bson.D{
		{"platform", msg.Platform},
		{"user_id", msg.UserID},
		{"channel", msg.Channel},
		{"last_message", bson.D{{"$cond", bson.A{newer, bson.D{{"$literal", msg.Text}}, "$last_message"}}}},
		{"last_time", bson.D{{"$max", bson.A{"$last_time", msg.CreatedAt}}}},
		{"incoming_count", bson.D{{"$ifNull", bson.A{"$incoming_count", 0}}}},
		{"updated_at", time.Now().UTC()},
	}
	if isIncoming {
		set = append(set,
			bson.E{Key: "last_incoming_at", Value: bson.D{{"$max", bson.A{"$last_incoming_at", msg.CreatedAt}}}},
		)
	}
	update := mongo.Pipeline{{{Key: "$set", Value: set}}}
	if isIncoming {
		update = append(update, bson.D{{"$set", bson.D{{"incoming_count", bson.D{{"$add", bson.A{"$incoming_count", 1}}}}}}})
	}
	_, err := m.collection(chatSummariesCollection).UpdateOne(m.ctx,
		summaryKeyFilter(msg.Platform, msg.UserID, msg.Channel), update, options.Update().SetUpsert(true))
	if err != nil && m.log != nil {
		m.log.Error("chat summary update failed",
			slog.String("platform", msg.Platform),
			slog.String("user_id", msg.UserID),
			slog.String("error", err.Error()),
		)
	}
	m.summaryVersion.Add(1)
}

// RebuildChatSummaries recomputes every chat summary from the message history in one
// aggregation, then recomputes the chats that got messages while it ran, and marks the
// summaries ready. It runs at every startup, which also repairs any drift.
func (m *MongoDB) RebuildChatSummaries() error {
	started := time.Now().UTC()
	pipeline := mongo.Pipeline{
		{{Key: "$sort", Value: bson.D{{"created_at", -1}}}},
		{{Key: "$group", Value: bson.D{
			{"_id", bson.D{
				{"platform", "$platform"},
				{"user_id", "$user_id"},
				{"channel", bson.D{{"$ifNull", bson.A{"$channel", ""}}}},
			}},
			{"last_message", bson.D{{"$first", "$text"}}},
			{"last_time", bson.D{{"$first", "$created_at"}}},
			{"last_incoming_at", bson.D{{"$max", bson.D{{"$cond", bson.A{
				bson.D{{"$eq", bson.A{"$direction", "incoming"}}}, "$created_at", nil,
			}}}}}},
			{"incoming_count", bson.D{{"$sum", bson.D{{"$cond", bson.A{
				bson.D{{"$eq", bson.A{"$direction", "incoming"}}}, 1, 0,
			}}}}}},
		}}},
	}
	cursor, err := m.collection(chatMessagesCollection).Aggregate(m.ctx, pipeline,
		options.Aggregate().SetAllowDiskUse(true))
	if err != nil {
		return fmt.Errorf("aggregate chat summaries: %w", err)
	}
	var rows []struct {
		ID struct {
			Platform string `bson:"platform"`
			UserID   string `bson:"user_id"`
			Channel  string `bson:"channel"`
		} `bson:"_id"`
		LastMessage    string     `bson:"last_message"`
		LastTime       time.Time  `bson:"last_time"`
		LastIncomingAt *time.Time `bson:"last_incoming_at"`
		IncomingCount  int        `bson:"incoming_count"`
	}
	if err = cursor.All(m.ctx, &rows); err != nil {
		return fmt.Errorf("decode chat summaries: %w", err)
	}

	now := time.Now().UTC()
	writes := make([]mongo.WriteModel, 0, len(rows))
	for _, r := range rows {
		doc := chatSummaryDoc{
			Platform:       r.ID.Platform,
			UserID:         r.ID.UserID,
			Channel:        r.ID.Channel,
			LastMessage:    r.LastMessage,
			LastTime:       r.LastTime,
			LastIncomingAt: r.LastIncomingAt,
			IncomingCount:  r.IncomingCount,
			UpdatedAt:      now,
		}
		writes = append(writes, mongo.NewReplaceOneModel().
			SetFilter(summaryKeyFilter(doc.Platform, doc.UserID, doc.Channel)).
			SetReplacement(doc).
			SetUpsert(true))
	}
	summaries := m.collection(chatSummariesCollection)
	for start := 0; start < len(writes); start += 500 {
		end := min(start+500, len(writes))
		if _, err = summaries.BulkWrite(m.ctx, writes[start:end], options.BulkWrite().SetOrdered(false)); err != nil {
			return fmt.Errorf("write chat summaries: %w", err)
		}
	}

	// Messages saved while the aggregation ran may have been overwritten by the snapshot.
	if err = m.refreshChatsSince(started); err != nil {
		return err
	}
	m.summariesReady.Store(true)
	m.summaryVersion.Add(1)
	return nil
}

// refreshChatsSince recomputes the summaries of the chats with a message created at or
// after since.
func (m *MongoDB) refreshChatsSince(since time.Time) error {
	cursor, err := m.collection(chatMessagesCollection).Aggregate(m.ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{"created_at", bson.D{{"$gte", since}}}}}},
		{{Key: "$group", Value: bson.D{{"_id", bson.D{
			{"platform", "$platform"},
			{"user_id", "$user_id"},
			{"channel", bson.D{{"$ifNull", bson.A{"$channel", ""}}}},
		}}}}},
	})
	if err != nil {
		return fmt.Errorf("find chats with new messages: %w", err)
	}
	var keys []struct {
		ID struct {
			Platform string `bson:"platform"`
			UserID   string `bson:"user_id"`
			Channel  string `bson:"channel"`
		} `bson:"_id"`
	}
	if err = cursor.All(m.ctx, &keys); err != nil {
		return fmt.Errorf("decode chats with new messages: %w", err)
	}
	for _, k := range keys {
		m.refreshChatSummary(k.ID.Platform, k.ID.UserID, k.ID.Channel)
	}
	return nil
}

// listChatSummaries returns the stored summaries, newest chat first.
func (m *MongoDB) listChatSummaries() ([]entity.ChatSummary, error) {
	cursor, err := m.collection(chatSummariesCollection).Find(m.ctx, bson.D{},
		options.Find().SetSort(bson.D{{"last_time", -1}}).SetProjection(bson.D{{"_id", 0}, {"updated_at", 0}}))
	if err != nil {
		return nil, fmt.Errorf("mongodb find chat summaries: %w", err)
	}
	var list []entity.ChatSummary
	if err = cursor.All(m.ctx, &list); err != nil {
		return nil, fmt.Errorf("mongodb decode chat summaries: %w", err)
	}
	return list, nil
}

// CountIncomingSince counts, per chat key (entity.ChatKey), the incoming messages created
// after the given time. Only the chats in since are counted.
func (m *MongoDB) CountIncomingSince(since map[string]time.Time) (map[string]int, error) {
	result := make(map[string]int, len(since))
	if len(since) == 0 {
		return result, nil
	}
	var or bson.A
	for key, at := range since {
		platform, userID, channel, ok := splitChatKey(key)
		if !ok {
			continue
		}
		result[key] = 0
		or = append(or, bson.D{
			{"platform", platform},
			{"user_id", userID},
			channelFilter(channel),
			{"created_at", bson.D{{"$gt", at}}},
		})
	}
	if len(or) == 0 {
		return result, nil
	}
	counts, err := m.countIncomingBy(bson.D{{"direction", "incoming"}, {"$or", or}})
	if err != nil {
		return nil, fmt.Errorf("mongodb count incoming since: %w", err)
	}
	for key, n := range counts {
		result[key] = n
	}
	return result, nil
}

// countIncomingBy counts the messages matching match, per chat key.
func (m *MongoDB) countIncomingBy(match bson.D) (map[string]int, error) {
	cursor, err := m.collection(chatMessagesCollection).Aggregate(m.ctx, mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$group", Value: bson.D{
			{"_id", bson.D{{"platform", "$platform"}, {"user_id", "$user_id"}, {"channel", "$channel"}}},
			{"count", bson.D{{"$sum", 1}}},
		}}},
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID struct {
			Platform string `bson:"platform"`
			UserID   string `bson:"user_id"`
			Channel  string `bson:"channel"`
		} `bson:"_id"`
		Count int `bson:"count"`
	}
	if err = cursor.All(m.ctx, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[entity.ChatKey(r.ID.Platform, r.ID.UserID, r.ID.Channel)] = r.Count
	}
	return out, nil
}

// splitChatKey is the inverse of entity.ChatKey.
func splitChatKey(key string) (platform, userID, channel string, ok bool) {
	parts := strings.SplitN(key, ":", 3)
	if len(parts) < 2 {
		return "", "", "", false
	}
	if len(parts) == 3 {
		channel = parts[2]
	}
	return parts[0], parts[1], channel, true
}

// moveGroupSummaries recomputes the summaries of a migrated Telegram group: the old chat
// id has no messages left, so its summaries go, and the new id gets its own.
func (m *MongoDB) moveGroupSummaries(oldID, newID string) {
	summaries := m.collection(chatSummariesCollection)
	var channels []string
	for _, id := range []string{oldID, newID} {
		values, err := summaries.Distinct(m.ctx, "channel", bson.D{{"platform", entity.PlatformTelegramGroup}, {"user_id", id}})
		if err != nil {
			continue
		}
		for _, v := range values {
			if s, ok := v.(string); ok {
				channels = append(channels, s)
			}
		}
	}
	if _, err := summaries.DeleteMany(m.ctx, bson.D{{"platform", entity.PlatformTelegramGroup}, {"user_id", oldID}}); err != nil && m.log != nil {
		m.log.Error("chat summary: dropping migrated group failed", slog.String("error", err.Error()))
	}
	seen := make(map[string]bool)
	for _, ch := range channels {
		if !seen[ch] {
			seen[ch] = true
			m.refreshChatSummary(entity.PlatformTelegramGroup, newID, ch)
		}
	}
}
