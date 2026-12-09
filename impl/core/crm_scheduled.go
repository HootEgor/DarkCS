package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/entity"
	"DarkCS/internal/lib/safego"
	"DarkCS/internal/ws"
)

// Scheduled CRM messages. A manager schedules a reply with the same fields as an
// immediate one (text, author_name, mentions, reply_to); everything that can be checked
// up front is checked when scheduling, the rest (the chat still reachable, the reply
// target still there) when it is sent. Only the author (X-Operator-Id) may edit or cancel
// it, and only while it is pending. The worker sends due messages through SendCrmMessage,
// so a scheduled reply is stored and broadcast exactly like an immediate one.

// Worker timing: due messages are picked up within scheduledTick; a message still
// "sending" scheduledStaleAfter after its claim was interrupted by a crash or restart.
const (
	scheduledTick       = 20 * time.Second
	scheduledStaleAfter = 10 * time.Minute
	// scheduledBatch caps the messages sent per tick, so one tick cannot run for long.
	scheduledBatch = 50
)

// checkSendAt validates a send time against now.
func checkSendAt(sendAt, now time.Time) error {
	if sendAt.Before(now.Add(entity.ScheduleMinLead)) || sendAt.After(now.Add(entity.ScheduleMaxLead)) {
		return entity.ErrSendAtInvalid
	}
	return nil
}

// ScheduleCrmMessage stores a manager reply to be sent at sendAt and returns it. The
// chat must be reachable now (as for an immediate send); operatorID is required because
// only the author may change the message later.
func (c *Core) ScheduleCrmMessage(platform, userID, channel, text, operatorID, authorName string, mentions []entity.Mention, replyTo string, sendAt time.Time) (*entity.ScheduledMessage, error) {
	if operatorID == "" {
		return nil, entity.ErrOperatorRequired
	}
	if strings.TrimSpace(text) == "" {
		return nil, entity.ErrTextRequired
	}
	now := time.Now()
	if err := checkSendAt(sendAt, now); err != nil {
		return nil, err
	}
	authorName = entity.NormalizeAuthorName(authorName)
	if _, err := c.validateCrmText(platform, userID, channel, text, authorName, mentions, replyTo); err != nil {
		return nil, err
	}
	if _, err := c.crmMessenger(platform, userID, channel); err != nil {
		return nil, err
	}

	msg := entity.ScheduledMessage{
		ID:         primitive.NewObjectID(),
		Platform:   platform,
		UserID:     userID,
		Channel:    channel,
		Text:       text,
		Mentions:   mentions,
		AuthorName: authorName,
		ReplyTo:    replyTo,
		SendAt:     sendAt.UTC(),
		OperatorID: operatorID,
		Status:     entity.ScheduledPending,
		CreatedAt:  now.UTC(),
		UpdatedAt:  now.UTC(),
	}
	if err := c.repo.InsertScheduledMessage(msg); err != nil {
		return nil, err
	}
	c.broadcastScheduled(ws.EventScheduledCreated, &msg)
	return &msg, nil
}

// ListScheduledMessages returns the pending scheduled messages of a chat, soonest first.
func (c *Core) ListScheduledMessages(platform, userID, channel string) ([]entity.ScheduledMessage, error) {
	return c.repo.ListPendingScheduledMessages(platform, userID, channel)
}

// UpdateScheduledMessage changes the text and/or send time (nil = unchanged) of a
// pending message of operatorID. mentions replace the stored ones when non-nil; when only
// the text changes, the stored mentions must still fit it.
func (c *Core) UpdateScheduledMessage(id, operatorID string, text *string, mentions []entity.Mention, sendAt *time.Time) (*entity.ScheduledMessage, error) {
	msg, err := c.ownPendingScheduled(id, operatorID)
	if err != nil {
		return nil, err
	}
	newText, newMentions, newSendAt := msg.Text, msg.Mentions, msg.SendAt
	if text != nil {
		if strings.TrimSpace(*text) == "" {
			return nil, entity.ErrTextRequired
		}
		newText = *text
	}
	if mentions != nil {
		newMentions = mentions
	}
	if sendAt != nil {
		if err := checkSendAt(*sendAt, time.Now()); err != nil {
			return nil, err
		}
		newSendAt = sendAt.UTC()
	}
	// The reply target was checked when scheduling; only the text-dependent parts here.
	if _, err := c.validateCrmText(msg.Platform, msg.UserID, msg.Channel, newText, msg.AuthorName, newMentions, ""); err != nil {
		return nil, err
	}

	updated, err := c.repo.UpdatePendingScheduledMessage(msg.ID, newText, newMentions, newSendAt)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, entity.ErrScheduledNotPending // claimed by the worker meanwhile
	}
	c.broadcastScheduled(ws.EventScheduledUpdated, updated)
	return updated, nil
}

// CancelScheduledMessage cancels a pending message of operatorID (kept as canceled).
func (c *Core) CancelScheduledMessage(id, operatorID string) (*entity.ScheduledMessage, error) {
	msg, err := c.ownPendingScheduled(id, operatorID)
	if err != nil {
		return nil, err
	}
	canceled, err := c.repo.CancelPendingScheduledMessage(msg.ID)
	if err != nil {
		return nil, err
	}
	if canceled == nil {
		return nil, entity.ErrScheduledNotPending
	}
	c.broadcastScheduled(ws.EventScheduledDeleted, canceled)
	return canceled, nil
}

// ownPendingScheduled loads a scheduled message that operatorID may change: it exists,
// operatorID is its author and it is still pending.
func (c *Core) ownPendingScheduled(id, operatorID string) (*entity.ScheduledMessage, error) {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return nil, entity.ErrScheduledNotFound
	}
	msg, err := c.repo.GetScheduledMessage(oid)
	if err != nil {
		return nil, fmt.Errorf("get scheduled message %s: %w", id, err)
	}
	if msg == nil {
		return nil, entity.ErrScheduledNotFound
	}
	if operatorID == "" || msg.OperatorID != operatorID {
		return nil, entity.ErrScheduledNotAuthor
	}
	if msg.Status != entity.ScheduledPending {
		return nil, entity.ErrScheduledNotPending
	}
	return msg, nil
}

// StartScheduledMessages starts the worker that sends due scheduled messages, every
// scheduledTick until ctx is done. Messages left "sending" by a previous process for
// longer than scheduledStaleAfter are first put back to pending (they may be sent twice;
// losing them would be worse). Needs the database and the messengers to be set.
func (c *Core) StartScheduledMessages(ctx context.Context) {
	if c.repo == nil {
		return
	}
	if n, err := c.repo.ResetStaleScheduledMessages(time.Now().Add(-scheduledStaleAfter)); err != nil {
		c.log.Error("failed to reset stale scheduled messages", slog.String("error", err.Error()))
	} else if n > 0 {
		c.log.Warn("scheduled messages interrupted while sending are pending again", slog.Int64("count", n))
	}

	safego.Go(c.log, "scheduled messages", func() {
		ticker := time.NewTicker(scheduledTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				safego.Run(c.log, "scheduled messages tick", func() { c.sendDueScheduled(ctx) })
			}
		}
	})
}

// sendDueScheduled claims and sends due messages one by one, up to scheduledBatch.
func (c *Core) sendDueScheduled(ctx context.Context) {
	for i := 0; i < scheduledBatch && ctx.Err() == nil; i++ {
		msg, err := c.repo.ClaimDueScheduledMessage(time.Now())
		if err != nil {
			c.log.Error("failed to claim scheduled message", slog.String("error", err.Error()))
			return
		}
		if msg == nil {
			return
		}
		c.sendScheduled(msg)
	}
}

// sendScheduled sends one claimed message and records the outcome: sent ends with
// scheduled_deleted (SendCrmMessage already broadcast new_message), failed with
// scheduled_updated carrying status "failed" and the error.
func (c *Core) sendScheduled(msg *entity.ScheduledMessage) {
	sent, sendErr := c.SendCrmMessage(msg.Platform, msg.UserID, msg.Channel, msg.Text, msg.OperatorID, msg.AuthorName, msg.Mentions, msg.ReplyTo)

	status, errText, sentID, event := entity.ScheduledSent, "", "", ws.EventScheduledDeleted
	if sendErr != nil {
		status, errText, event = entity.ScheduledFailed, scheduledErrorText(sendErr), ws.EventScheduledUpdated
		c.log.Error("failed to send scheduled message",
			slog.String("id", msg.ID.Hex()),
			slog.String("platform", msg.Platform),
			slog.String("user_id", msg.UserID),
			slog.String("error", sendErr.Error()),
		)
	} else {
		sentID = sent.ID.Hex()
	}

	finished, err := c.repo.FinishScheduledMessage(msg.ID, status, errText, sentID)
	if err != nil {
		c.log.Error("failed to record scheduled message outcome",
			slog.String("id", msg.ID.Hex()),
			slog.String("status", status),
			slog.String("error", err.Error()),
		)
		return
	}
	if finished != nil {
		c.broadcastScheduled(event, finished)
	}
}

// scheduledErrorText is the error stored on a failed message: the manager-facing text of
// a CrmError, otherwise the error itself.
func scheduledErrorText(err error) string {
	if ce, ok := entity.IsCrmError(err); ok {
		return ce.Message
	}
	return err.Error()
}

// broadcastScheduled sends a scheduled message event when the hub is set.
func (c *Core) broadcastScheduled(eventType string, msg *entity.ScheduledMessage) {
	if c.wsHub != nil {
		c.wsHub.BroadcastScheduled(eventType, *msg)
	}
}
