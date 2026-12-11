package repository

import (
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"

	"DarkCS/entity"
)

// Participant reactions must not move updated_at: the change feed (GET /crm/messages)
// is keyed on it and feeds the CRM's dialog analysis, which must not see reactions.
func TestParticipantReactionUpdatesKeepUpdatedAt(t *testing.T) {
	reactions := []entity.ParticipantReaction{{
		Type: entity.ReactionTypeEmoji, Emoji: "👍", UserID: 7, AuthorName: "$name", At: time.Now(),
	}}
	updates := map[string]any{
		"user":             participantReactionsUpdate(7, 0, reactions),
		"user removed all": participantReactionsUpdate(7, 0, nil),
		"actor chat":       participantReactionsUpdate(0, -100500, reactions),
		"counts":           reactionCountsUpdate([]entity.ReactionCount{{Type: entity.ReactionTypeEmoji, Emoji: "🔥", Count: 3}}),
		"counts removed":   reactionCountsUpdate(nil),
	}
	for name, u := range updates {
		t.Run(name, func(t *testing.T) {
			doc := bson.M{"u": u}
			raw, err := bson.MarshalExtJSON(doc, false, false)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if s := string(raw); strings.Contains(s, "updated_at") {
				t.Fatalf("update touches updated_at: %s", s)
			}
		})
	}
}

// The new reactions are inserted as a literal (a name starting with "$" is not a field
// path), the reactor's old entries are filtered by its own key, and an empty result
// removes the field.
func TestParticipantReactionsUpdateShape(t *testing.T) {
	reactions := []entity.ParticipantReaction{{Type: entity.ReactionTypeEmoji, Emoji: "👍", UserID: 7, AuthorName: "$name"}}

	raw, err := bson.MarshalExtJSON(bson.M{"u": participantReactionsUpdate(7, 0, reactions)}, false, false)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(raw)
	for _, want := range []string{`"$literal"`, `"$$r.user_id"`, `"$$REMOVE"`, `"$name"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("user update lacks %s: %s", want, s)
		}
	}
	if strings.Contains(s, "$$r.actor_chat_id") {
		t.Fatalf("user update filters by actor chat: %s", s)
	}

	raw, err = bson.MarshalExtJSON(bson.M{"u": participantReactionsUpdate(0, -100500, nil)}, false, false)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if s := string(raw); !strings.Contains(s, "$$r.actor_chat_id") || !strings.Contains(s, `"$literal":[]`) {
		t.Fatalf("anonymous removal: %s", s)
	}
}
