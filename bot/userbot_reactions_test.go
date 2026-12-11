package bot

import (
	"testing"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"

	"DarkCS/entity"
)

func TestParticipantReactionUpdate(t *testing.T) {
	group := tgbotapi.Chat{Id: -100500, Type: "supergroup", Title: "Dealers"}

	t.Run("group member sets three kinds", func(t *testing.T) {
		u, ok := participantReactionUpdate(&tgbotapi.MessageReactionUpdated{
			Chat:      group,
			MessageId: 42,
			User:      &tgbotapi.User{Id: 7, FirstName: "Olena", LastName: "K", Username: "olena"},
			Date:      1765400000,
			NewReaction: []tgbotapi.ReactionType{
				tgbotapi.ReactionTypeEmoji{Emoji: "👍"},
				tgbotapi.ReactionTypeCustomEmoji{CustomEmojiId: "5368324170671202286"},
				tgbotapi.ReactionTypePaid{},
			},
		})
		if !ok {
			t.Fatal("update dropped")
		}
		if u.Platform != entity.PlatformTelegramGroup || u.UserID != "-100500" || u.TgMessageID != 42 || u.ActorUserID != 7 {
			t.Fatalf("target = %+v", u)
		}
		if len(u.Reactions) != 3 {
			t.Fatalf("reactions = %+v", u.Reactions)
		}
		r := u.Reactions
		if r[0].Type != entity.ReactionTypeEmoji || r[0].Emoji != "👍" || r[0].UserID != 7 || r[0].AuthorName != "Olena K" || r[0].AuthorUsername != "olena" {
			t.Fatalf("emoji reaction = %+v", r[0])
		}
		if r[1].Type != entity.ReactionTypeCustomEmoji || r[1].CustomEmojiID == "" || r[2].Type != entity.ReactionTypePaid {
			t.Fatalf("custom/paid = %+v %+v", r[1], r[2])
		}
		if r[0].At.Unix() != 1765400000 {
			t.Fatalf("at = %v", r[0].At)
		}
	})

	t.Run("removal is an empty set", func(t *testing.T) {
		u, ok := participantReactionUpdate(&tgbotapi.MessageReactionUpdated{
			Chat:        tgbotapi.Chat{Id: 7, Type: "private"},
			MessageId:   5,
			User:        &tgbotapi.User{Id: 7, FirstName: "Client"},
			OldReaction: []tgbotapi.ReactionType{tgbotapi.ReactionTypeEmoji{Emoji: "👍"}},
		})
		if !ok || u.Platform != entity.PlatformTelegram || u.UserID != "7" || len(u.Reactions) != 0 {
			t.Fatalf("removal = %+v, ok=%v", u, ok)
		}
	})

	t.Run("anonymous admin reacts as the group", func(t *testing.T) {
		u, ok := participantReactionUpdate(&tgbotapi.MessageReactionUpdated{
			Chat:        group,
			MessageId:   9,
			ActorChat:   &group,
			NewReaction: []tgbotapi.ReactionType{tgbotapi.ReactionTypeEmoji{Emoji: "🔥"}},
		})
		if !ok || u.ActorUserID != 0 || u.ActorChatID != -100500 || u.AuthorName != "Dealers" || u.Reactions[0].ActorChatID != -100500 {
			t.Fatalf("anonymous = %+v, ok=%v", u, ok)
		}
	})

	t.Run("channels and reactor-less updates are dropped", func(t *testing.T) {
		if _, ok := participantReactionUpdate(&tgbotapi.MessageReactionUpdated{
			Chat: tgbotapi.Chat{Id: -1001, Type: "channel"}, User: &tgbotapi.User{Id: 7},
		}); ok {
			t.Fatal("channel reaction kept")
		}
		if _, ok := participantReactionUpdate(&tgbotapi.MessageReactionUpdated{Chat: group}); ok {
			t.Fatal("update without a reactor kept")
		}
	})
}

// Telegram remembers allowed_updates, so both reaction updates must be listed explicitly.
func TestAllowedUpdatesListReactions(t *testing.T) {
	for _, want := range []string{"message_reaction", "message_reaction_count"} {
		found := false
		for _, u := range allowedUpdates {
			found = found || u == want
		}
		if !found {
			t.Fatalf("allowedUpdates lacks %s", want)
		}
	}
}
