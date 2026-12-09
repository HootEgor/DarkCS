package repository

import (
	"fmt"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"

	"DarkCS/entity"
)

// chatUserProjection keeps the fields the CRM chat list needs. A user document also
// carries the whole AI conversation, which the list must not load.
var chatUserProjection = bson.D{
	{"_id", 1},
	{"uuid", 1},
	{"name", 1},
	{"phone", 1},
	{"telegram_id", 1},
	{"telegram_username", 1},
	{"instagram_id", 1},
	{"instagram_username", 1},
}

// findChatUsers returns the users whose field matches one of values, with the chat-list
// projection only. An empty values list asks nothing.
func (m *MongoDB) findChatUsers(field string, values bson.A) ([]entity.User, error) {
	if len(values) == 0 {
		return nil, nil
	}
	cursor, err := m.collection(usersCollection).Find(m.ctx,
		bson.D{{field, bson.D{{"$in", values}}}},
		options.Find().SetProjection(chatUserProjection),
	)
	if err != nil {
		return nil, fmt.Errorf("mongodb find users by %s: %w", field, err)
	}
	var users []entity.User
	if err = cursor.All(m.ctx, &users); err != nil {
		return nil, fmt.Errorf("mongodb decode users by %s: %w", field, err)
	}
	return users, nil
}

// GetUsersByTelegramIDs returns the users with one of the Telegram ids, in one query.
func (m *MongoDB) GetUsersByTelegramIDs(ids []int64) ([]entity.User, error) {
	values := make(bson.A, 0, len(ids))
	for _, id := range ids {
		if id != 0 {
			values = append(values, id)
		}
	}
	return m.findChatUsers("telegram_id", values)
}

// GetUsersByInstagramIDs returns the users with one of the Instagram ids, in one query.
func (m *MongoDB) GetUsersByInstagramIDs(ids []string) ([]entity.User, error) {
	values := make(bson.A, 0, len(ids))
	for _, id := range ids {
		if id != "" {
			values = append(values, id)
		}
	}
	return m.findChatUsers("instagram_id", values)
}

// GetUsersByPhones returns the users with one of the phones, in one query. Phones are
// compared in the stored "+digits" form (entity.NormalizePhone).
func (m *MongoDB) GetUsersByPhones(phones []string) ([]entity.User, error) {
	values := make(bson.A, 0, len(phones))
	for _, p := range phones {
		if p = entity.NormalizePhone(p); p != "" {
			values = append(values, p)
		}
	}
	return m.findChatUsers("phone", values)
}

// GetBusinessContacts returns the cached Telegram profiles of the clients, in one query.
func (m *MongoDB) GetBusinessContacts(userIDs []string) ([]entity.BusinessContact, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	values := make(bson.A, 0, len(userIDs))
	for _, id := range userIDs {
		values = append(values, id)
	}
	cursor, err := m.collection(businessContactsCollection).Find(m.ctx, bson.D{{"user_id", bson.D{{"$in", values}}}})
	if err != nil {
		return nil, fmt.Errorf("mongodb find business contacts: %w", err)
	}
	var contacts []entity.BusinessContact
	if err = cursor.All(m.ctx, &contacts); err != nil {
		return nil, fmt.Errorf("mongodb decode business contacts: %w", err)
	}
	return contacts, nil
}
