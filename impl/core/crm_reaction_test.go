package core

import (
	"errors"
	"io"
	"log/slog"
	"testing"

	"DarkCS/entity"
)

// reactionRepo records participant reaction writes and bot-admin flags; any other method
// panics through the nil embedded interface.
type reactionRepo struct {
	Repository
	updates  []entity.ParticipantReactionUpdate
	counts   [][]entity.ReactionCount
	found    bool
	botAdmin map[int64]bool
}

func (r *reactionRepo) SetParticipantReactions(u entity.ParticipantReactionUpdate) (*entity.ChatMessage, error) {
	r.updates = append(r.updates, u)
	if !r.found {
		return nil, nil
	}
	return &entity.ChatMessage{Platform: u.Platform, UserID: u.UserID, TgMessageID: u.TgMessageID, ParticipantReactions: u.Reactions}, nil
}

func (r *reactionRepo) SetReactionCounts(platform, userID string, tgMessageID int64, counts []entity.ReactionCount) (*entity.ChatMessage, error) {
	r.counts = append(r.counts, counts)
	return nil, nil
}

func (r *reactionRepo) SetTelegramGroupBotAdmin(chatID int64, isAdmin bool) error {
	if r.botAdmin == nil {
		r.botAdmin = make(map[int64]bool)
	}
	r.botAdmin[chatID] = isAdmin
	return nil
}

func newReactionCore(repo Repository) *Core {
	c := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.SetRepository(repo)
	return c
}

// A reaction on a message that is not stored (a chat that is not relayed) is ignored,
// not an error, and nothing is broadcast.
func TestSaveParticipantReactionUnknownMessage(t *testing.T) {
	repo := &reactionRepo{}
	c := newReactionCore(repo)
	u := entity.ParticipantReactionUpdate{Platform: entity.PlatformTelegramGroup, UserID: "-100", TgMessageID: 5, ActorUserID: 7}
	if err := c.SaveParticipantReaction(u); err != nil {
		t.Fatalf("SaveParticipantReaction: %v", err)
	}
	if len(repo.updates) != 1 || repo.updates[0].ActorUserID != 7 {
		t.Fatalf("updates = %+v", repo.updates)
	}
	if err := c.SaveReactionCounts(entity.PlatformTelegramGroup, "-100", 5, nil); err != nil {
		t.Fatalf("SaveReactionCounts: %v", err)
	}
}

func TestSaveParticipantReactionStored(t *testing.T) {
	repo := &reactionRepo{found: true}
	c := newReactionCore(repo)
	u := entity.ParticipantReactionUpdate{
		Platform: entity.PlatformTelegram, UserID: "7", TgMessageID: 5, ActorUserID: 7,
		Reactions: []entity.ParticipantReaction{{Type: entity.ReactionTypeEmoji, Emoji: "👍", UserID: 7}},
	}
	if err := c.SaveParticipantReaction(u); err != nil {
		t.Fatalf("SaveParticipantReaction: %v", err)
	}
}

// adminInspector answers BotIsGroupAdmin; the GroupInspector methods are not used.
type adminInspector struct {
	GroupInspector
	admin map[int64]bool
	err   error
}

func (i adminInspector) BotIsGroupAdmin(chatID int64) (bool, error) {
	return i.admin[chatID], i.err
}

func TestRefreshBotAdmin(t *testing.T) {
	repo := &reactionRepo{}
	c := newReactionCore(repo)
	c.SetGroupInspector(adminInspector{admin: map[int64]bool{-1: true, -2: false}})

	yes := true
	for _, tt := range []struct {
		group       entity.TelegramGroup
		wantAdmin   bool
		wantWritten bool
	}{
		{entity.TelegramGroup{ChatID: -1}, true, true},                    // unknown → stored
		{entity.TelegramGroup{ChatID: -2, BotIsAdmin: &yes}, false, true}, // demoted → stored
		{entity.TelegramGroup{ChatID: -1, BotIsAdmin: &yes}, true, false}, // unchanged → no write
	} {
		delete(repo.botAdmin, tt.group.ChatID)
		isAdmin, ok := c.refreshBotAdmin(&tt.group)
		if !ok || isAdmin != tt.wantAdmin {
			t.Fatalf("group %d: admin=%v ok=%v", tt.group.ChatID, isAdmin, ok)
		}
		if _, written := repo.botAdmin[tt.group.ChatID]; written != tt.wantWritten {
			t.Fatalf("group %d: written=%v", tt.group.ChatID, written)
		}
	}

	c.SetGroupInspector(adminInspector{err: errors.New("forbidden")})
	if _, ok := c.refreshBotAdmin(&entity.TelegramGroup{ChatID: -3}); ok {
		t.Fatal("failed check reported as ok")
	}
}
