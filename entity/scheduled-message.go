package entity

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// Statuses of a ScheduledMessage. Only pending messages can be edited or canceled; the
// worker moves pending → sending → sent | failed. A message left "sending" by a crash is
// put back to pending on the next start.
const (
	ScheduledPending  = "pending"
	ScheduledSending  = "sending"
	ScheduledSent     = "sent"
	ScheduledFailed   = "failed"
	ScheduledCanceled = "canceled"
)

// Limits of ScheduledMessage.SendAt relative to the time it is set.
const (
	ScheduleMinLead = time.Minute
	ScheduleMaxLead = 365 * 24 * time.Hour
)

// ScheduledMessage is a CRM manager reply to be sent later (collection
// crm-scheduled-messages). At SendAt the worker sends it exactly like an immediate CRM
// reply (core.SendCrmMessage) with the stored operator, signature, mentions and reply_to;
// SentMessageID is then the id of the stored chat message. Records are kept after
// sending, failing or canceling (soft) for history.
type ScheduledMessage struct {
	ID         primitive.ObjectID `json:"id" bson:"_id,omitempty"`
	Platform   string             `json:"platform" bson:"platform"`
	UserID     string             `json:"user_id" bson:"user_id"`
	Channel    string             `json:"channel,omitempty" bson:"channel"` // stored even when empty, so a chat is matched by equality
	Text       string             `json:"text" bson:"text"`
	Mentions   []Mention          `json:"mentions,omitempty" bson:"mentions,omitempty"`
	AuthorName string             `json:"author_name,omitempty" bson:"author_name,omitempty"`
	// ReplyTo is the CRM id (hex) of the chat message to quote, as on send.
	ReplyTo    string    `json:"reply_to,omitempty" bson:"reply_to,omitempty"`
	SendAt     time.Time `json:"send_at" bson:"send_at"`
	OperatorID string    `json:"operator_id" bson:"operator_id"`
	Status     string    `json:"status" bson:"status"`
	// Error is why the send failed (status failed).
	Error         string    `json:"error,omitempty" bson:"error,omitempty"`
	SentMessageID string    `json:"sent_message_id,omitempty" bson:"sent_message_id,omitempty"`
	CreatedAt     time.Time `json:"created_at" bson:"created_at"`
	UpdatedAt     time.Time `json:"updated_at" bson:"updated_at"`
}
