package telegram

import (
	"errors"
	"testing"

	"DarkCS/entity"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
)

// editAPI records edit/delete calls and answers with err.
type editAPI struct {
	fakeAPI
	err         error
	editOpts    []*tgbotapi.EditMessageTextOpts
	captionOpts *tgbotapi.EditMessageCaptionOpts
	method      string
	deletedIDs  []int64
	connection  string
}

func (a *editAPI) EditMessageText(_ string, opts *tgbotapi.EditMessageTextOpts) (*tgbotapi.Message, bool, error) {
	cp := *opts
	a.editOpts = append(a.editOpts, &cp)
	return nil, true, a.err
}

func (a *editAPI) EditMessageCaption(opts *tgbotapi.EditMessageCaptionOpts) (*tgbotapi.Message, bool, error) {
	a.captionOpts = opts
	return nil, true, a.err
}

func (a *editAPI) DeleteMessage(_ int64, id int64, _ *tgbotapi.DeleteMessageOpts) (bool, error) {
	a.method, a.deletedIDs = "deleteMessage", []int64{id}
	return a.err == nil, a.err
}

func (a *editAPI) DeleteMessages(_ int64, ids []int64, _ *tgbotapi.DeleteMessagesOpts) (bool, error) {
	a.method, a.deletedIDs = "deleteMessages", ids
	return a.err == nil, a.err
}

func (a *editAPI) DeleteBusinessMessages(conn string, ids []int64, _ *tgbotapi.DeleteBusinessMessagesOpts) (bool, error) {
	a.method, a.deletedIDs, a.connection = "deleteBusinessMessages", ids, conn
	return a.err == nil, a.err
}

func tgErr(code int, desc string) error {
	return &tgbotapi.TelegramError{Code: code, Description: desc}
}

func TestDeleteMessagesRoutesByContext(t *testing.T) {
	tests := []struct {
		name       string
		messenger  func(TelegramAPI) *Messenger
		ids        []int64
		wantMethod string
	}{
		{"bot single", NewMessenger, []int64{5}, "deleteMessage"},
		{"bot parts", NewMessenger, []int64{5, 6}, "deleteMessages"},
		{"group", func(api TelegramAPI) *Messenger { return NewGroupMessenger(api, 7) }, []int64{5, 6}, "deleteMessages"},
		{"business", func(api TelegramAPI) *Messenger { return NewBusinessMessenger(api, "conn-1") }, []int64{5}, "deleteBusinessMessages"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &editAPI{}
			if err := tt.messenger(api).DeleteMessages("42", tt.ids); err != nil {
				t.Fatal(err)
			}
			if api.method != tt.wantMethod || len(api.deletedIDs) != len(tt.ids) {
				t.Fatalf("called %s with %v", api.method, api.deletedIDs)
			}
		})
	}
}

func TestTelegramRefusalsMapToCrmErrors(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		delete bool
		want   error
	}{
		{"48h", tgErr(400, "Bad Request: message can't be deleted for everyone"), true, entity.ErrTgDeleteForbidden},
		{"delete not found", tgErr(400, "Bad Request: message to delete not found"), true, entity.ErrTgMessageGone},
		{"business rights", tgErr(400, "Bad Request: BUSINESS_CONNECTION_INVALID"), true, entity.ErrTgNoRights},
		{"forbidden", tgErr(403, "Forbidden: bot is not a member of the supergroup chat"), true, entity.ErrTgNoRights},
		{"edit forbidden", tgErr(400, "Bad Request: message can't be edited"), false, entity.ErrTgEditForbidden},
		{"edit not found", tgErr(400, "Bad Request: message to edit not found"), false, entity.ErrTgMessageGone},
		{"too long", tgErr(400, "Bad Request: MESSAGE_TOO_LONG"), false, entity.ErrTextTooLong},
		{"not enough rights", tgErr(400, "Bad Request: not enough rights to edit the message"), false, entity.ErrTgNoRights},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &editAPI{err: tt.err}
			m := NewBusinessMessenger(api, "conn-1")
			var err error
			if tt.delete {
				err = m.DeleteMessages("42", []int64{5})
			} else {
				err = m.EditText("42", 5, "x", nil, 0)
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestEditTextNotModifiedIsSuccess(t *testing.T) {
	api := &editAPI{err: tgErr(400, "Bad Request: message is not modified: specified new message content and reply markup are exactly the same")}
	if err := NewMessenger(api).EditText("42", 5, "same", nil, 0); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
}

func TestEditTextUnknownErrorPassesThrough(t *testing.T) {
	boom := errors.New("network down")
	api := &editAPI{err: boom}
	if err := NewMessenger(api).EditText("42", 5, "x", nil, 0); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestEditTextModes(t *testing.T) {
	api := &editAPI{}
	m := NewBusinessMessenger(api, "conn-1")
	if err := m.EditText("42", 5, "<b>A</b>\nhi", nil, 0); err != nil {
		t.Fatal(err)
	}
	o := api.editOpts[0]
	if o.ParseMode != "HTML" || o.BusinessConnectionId != "conn-1" || o.ChatId != 42 || o.MessageId != 5 {
		t.Fatalf("html edit opts = %+v", o)
	}

	if err := m.EditText("42", 5, "A\nhi @ivan_p", []entity.Mention{{Offset: 5, Length: 7}}, 1); err != nil {
		t.Fatal(err)
	}
	o = api.editOpts[1]
	if o.ParseMode != "" || len(o.Entities) != 2 || o.Entities[0].Type != "bold" || o.Entities[0].Length != 1 || o.Entities[1].Offset != 5 {
		t.Fatalf("entity edit opts = %+v", o)
	}
}

func TestEditTextRetriesPlainOnParseError(t *testing.T) {
	api := &parseFailAPI{}
	if err := NewMessenger(api).EditText("42", 5, "a < b", nil, 0); err != nil {
		t.Fatal(err)
	}
	if len(api.modes) != 2 || api.modes[0] != "HTML" || api.modes[1] != "" {
		t.Fatalf("parse modes tried: %v", api.modes)
	}
}

// parseFailAPI rejects HTML edits as unparsable.
type parseFailAPI struct {
	fakeAPI
	modes []string
}

func (a *parseFailAPI) EditMessageText(_ string, opts *tgbotapi.EditMessageTextOpts) (*tgbotapi.Message, bool, error) {
	a.modes = append(a.modes, opts.ParseMode)
	if opts.ParseMode == "HTML" {
		return nil, false, tgErr(400, "Bad Request: can't parse entities: unsupported start tag")
	}
	return nil, true, nil
}

func TestEditCaptionHTML(t *testing.T) {
	api := &editAPI{}
	if err := NewGroupMessenger(api, 7).EditCaption("-100", 9, "<b>A</b>", true); err != nil {
		t.Fatal(err)
	}
	if api.captionOpts == nil || api.captionOpts.ParseMode != "HTML" || api.captionOpts.MessageId != 9 {
		t.Fatalf("caption opts = %+v", api.captionOpts)
	}
}

func TestSendTextWithMentionsBoldAuthor(t *testing.T) {
	api := &fakeAPI{}
	if _, err := NewGroupMessenger(api, 7).SendTextWithMentions("-100", "Ola\nhi", nil, 3); err != nil {
		t.Fatal(err)
	}
	e := api.msgOpts.Entities
	if len(e) != 1 || e[0].Type != "bold" || e[0].Offset != 0 || e[0].Length != 3 {
		t.Fatalf("entities = %+v", e)
	}
}
