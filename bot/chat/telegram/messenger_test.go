package telegram

import (
	"strings"
	"testing"

	"DarkCS/entity"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
)

// fakeAPI records the options of the last calls.
type fakeAPI struct {
	TelegramAPI
	msgOpts    *tgbotapi.SendMessageOpts
	actionOpts *tgbotapi.SendChatActionOpts
	sent       int64
}

func (f *fakeAPI) SendMessage(_ int64, _ string, opts *tgbotapi.SendMessageOpts) (*tgbotapi.Message, error) {
	f.msgOpts = opts
	f.sent++
	return &tgbotapi.Message{MessageId: 100 + f.sent}, nil
}

func TestSendTextReturningIDReturnsFirstChunk(t *testing.T) {
	api := &fakeAPI{}
	m := NewBusinessMessenger(api, "conn-1")

	long := strings.Repeat("a", 5000) // split into two Telegram messages
	id, err := m.SendTextReturningID("42", long)
	if err != nil {
		t.Fatal(err)
	}
	if api.sent != 2 || id != 101 {
		t.Fatalf("sent %d messages, id %d; want 2 messages, id 101", api.sent, id)
	}
}

func (f *fakeAPI) SendChatAction(_ int64, _ string, opts *tgbotapi.SendChatActionOpts) (bool, error) {
	f.actionOpts = opts
	return true, nil
}

func TestBusinessMessengerSetsConnection(t *testing.T) {
	api := &fakeAPI{}
	m := NewBusinessMessenger(api, "conn-1")

	if err := m.SendText("42", "hi"); err != nil {
		t.Fatal(err)
	}
	if api.msgOpts == nil || api.msgOpts.BusinessConnectionId != "conn-1" || api.msgOpts.ParseMode != "HTML" {
		t.Fatalf("SendMessage opts = %+v", api.msgOpts)
	}

	if err := m.SendTyping("42"); err != nil {
		t.Fatal(err)
	}
	if api.actionOpts == nil || api.actionOpts.BusinessConnectionId != "conn-1" {
		t.Fatalf("SendChatAction opts = %+v", api.actionOpts)
	}
}

func TestBotMessengerHasNoConnection(t *testing.T) {
	api := &fakeAPI{}
	m := NewMessenger(api)

	if err := m.SendText("42", "hi"); err != nil {
		t.Fatal(err)
	}
	if api.msgOpts == nil || api.msgOpts.BusinessConnectionId != "" {
		t.Fatalf("SendMessage opts = %+v", api.msgOpts)
	}
	if err := m.SendTyping("42"); err != nil {
		t.Fatal(err)
	}
	if api.actionOpts != nil {
		t.Fatalf("bot typing must keep nil opts, got %+v", api.actionOpts)
	}
}

func TestGroupMessengerTopic(t *testing.T) {
	tests := []struct {
		name       string
		threadID   int64
		wantThread int64
	}{
		{"forum topic", 77, 77},
		{"general topic", 1, 0},
		{"plain group", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeAPI{}
			m := NewGroupMessenger(api, tt.threadID)

			if err := m.SendText("-100123", "hi"); err != nil {
				t.Fatal(err)
			}
			if api.msgOpts == nil || api.msgOpts.MessageThreadId != tt.wantThread || api.msgOpts.BusinessConnectionId != "" {
				t.Fatalf("SendMessage opts = %+v", api.msgOpts)
			}
			if err := m.SendTyping("-100123"); err != nil {
				t.Fatal(err)
			}
			if tt.wantThread == 0 && api.actionOpts != nil {
				t.Fatalf("typing without topic must keep nil opts, got %+v", api.actionOpts)
			}
			if tt.wantThread != 0 && (api.actionOpts == nil || api.actionOpts.MessageThreadId != tt.wantThread) {
				t.Fatalf("SendChatAction opts = %+v", api.actionOpts)
			}
		})
	}
}

func TestSendTextWithMentions(t *testing.T) {
	api := &fakeAPI{}
	m := NewGroupMessenger(api, 7)

	id, err := m.SendTextWithMentions("-100", "Hi @ivan_p and Olena", []entity.Mention{
		{Offset: 3, Length: 7},
		{Offset: 15, Length: 5, UserID: 42},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if id != 101 {
		t.Fatalf("id = %d, want 101", id)
	}
	opts := api.msgOpts
	if opts == nil || opts.ParseMode != "" || opts.MessageThreadId != 7 || len(opts.Entities) != 2 {
		t.Fatalf("unexpected options: %+v", opts)
	}
	if e := opts.Entities[0]; e.Type != "mention" || e.Offset != 3 || e.Length != 7 || e.User != nil {
		t.Fatalf("username mention = %+v", e)
	}
	if e := opts.Entities[1]; e.Type != "text_mention" || e.Offset != 15 || e.Length != 5 || e.User == nil || e.User.Id != 42 {
		t.Fatalf("text mention = %+v", e)
	}
}
