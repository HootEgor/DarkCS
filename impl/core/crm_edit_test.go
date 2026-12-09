package core

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"DarkCS/bot/chat"
	"DarkCS/entity"
)

// editRepo is an in-memory Repository for the CRM edit/delete paths; any other method
// panics through the nil embedded interface.
type editRepo struct {
	Repository
	msgs map[primitive.ObjectID]*entity.ChatMessage
}

func newEditRepo(msgs ...entity.ChatMessage) *editRepo {
	r := &editRepo{msgs: make(map[primitive.ObjectID]*entity.ChatMessage)}
	for i := range msgs {
		m := msgs[i]
		r.msgs[m.ID] = &m
	}
	return r
}

func (r *editRepo) SaveChatMessage(msg entity.ChatMessage) error {
	r.msgs[msg.ID] = &msg
	return nil
}

func (r *editRepo) GetChatMessage(id primitive.ObjectID) (*entity.ChatMessage, error) {
	m, ok := r.msgs[id]
	if !ok {
		return nil, nil
	}
	cp := *m
	return &cp, nil
}

func (r *editRepo) EditCrmChatMessage(id primitive.ObjectID, text string, mentions []entity.Mention, operatorID string, editedAt time.Time) (*entity.ChatMessage, error) {
	m, ok := r.msgs[id]
	if !ok || m.DeletedAt != nil {
		return nil, nil
	}
	if m.OriginalText == "" {
		m.OriginalText = m.Text
	}
	m.PreviousText, m.Text, m.Mentions = m.Text, text, mentions
	m.EditedAt, m.EditedBy = &editedAt, operatorID
	cp := *m
	return &cp, nil
}

func (r *editRepo) MarkChatMessageDeleted(id primitive.ObjectID, operatorID string, deletedAt time.Time) (*entity.ChatMessage, error) {
	m, ok := r.msgs[id]
	if !ok || m.DeletedAt != nil {
		return nil, nil
	}
	m.DeletedAt, m.DeletedBy = &deletedAt, operatorID
	cp := *m
	return &cp, nil
}

// editMessenger records sends, edits and deletions; err is returned by edits/deletions.
type editMessenger struct {
	chat.Messenger
	sentText    string
	editText    string
	editBold    int
	editCaption string
	captionHTML bool
	editedID    int64
	deleted     []int64
	err         error
}

func (m *editMessenger) SendTextReturningIDs(_, text string) ([]int64, error) {
	m.sentText = text
	return []int64{501}, nil
}

func (m *editMessenger) SendFileReturningID(_ string, file chat.FileMessage) (int64, error) {
	_, _ = io.Copy(io.Discard, file.Reader)
	m.editCaption, m.captionHTML = file.Caption, file.CaptionHTML
	return 601, nil
}

func (m *editMessenger) EditText(_ string, id int64, text string, _ []entity.Mention, boldLen int) error {
	m.editedID, m.editText, m.editBold = id, text, boldLen
	return m.err
}

func (m *editMessenger) EditCaption(_ string, id int64, caption string, html bool) error {
	m.editedID, m.editCaption, m.captionHTML = id, caption, html
	return m.err
}

func (m *editMessenger) DeleteMessages(_ string, ids []int64) error {
	m.deleted = ids
	return m.err
}

func newEditCore(repo Repository, m chat.Messenger) *Core {
	c := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.SetRepository(repo)
	c.messengers[entity.PlatformTelegram] = m
	return c
}

func managerMsg(text string) entity.ChatMessage {
	return entity.ChatMessage{
		ID:          primitive.NewObjectID(),
		Platform:    entity.PlatformTelegram,
		UserID:      "42",
		ChatID:      "42",
		Direction:   "outgoing",
		Sender:      "manager",
		Text:        text,
		TgMessageID: 77,
		CreatedAt:   time.Now(),
	}
}

func wantCrmError(t *testing.T, err error, want *entity.CrmError) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %s", err, want.Code)
	}
}

func TestSendCrmMessageSigned(t *testing.T) {
	repo, m := newEditRepo(), &editMessenger{}
	c := newEditCore(repo, m)

	msg, err := c.SendCrmMessage(entity.PlatformTelegram, "42", "", "a < b", "op-1", " Олена\nК. ", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if m.sentText != "<b>Олена К.</b>\na &lt; b" {
		t.Fatalf("sent %q", m.sentText)
	}
	stored := repo.msgs[msg.ID]
	if stored == nil || stored.Text != "a < b" || stored.AuthorName != "Олена К." || stored.TgMessageID != 501 {
		t.Fatalf("stored %+v", stored)
	}
	if msg.ID.IsZero() {
		t.Fatal("returned message has no id")
	}
}

func TestSendCrmMessageUnsignedUnchanged(t *testing.T) {
	m := &editMessenger{}
	c := newEditCore(newEditRepo(), m)
	if _, err := c.SendCrmMessage(entity.PlatformTelegram, "42", "", "<b>hi</b>", "", "", nil, ""); err != nil {
		t.Fatal(err)
	}
	if m.sentText != "<b>hi</b>" {
		t.Fatalf("unsigned text must go out as before, sent %q", m.sentText)
	}
}

func TestSendCrmFilesSignsCaption(t *testing.T) {
	m := &editMessenger{}
	repo := &fileRepo{editRepo: newEditRepo()}
	c := newEditCore(repo, m)
	msg, err := c.SendCrmFiles(entity.PlatformTelegram, "42", "", "", "", "Олена", []entity.Attachment{{FileID: primitive.NewObjectID(), Filename: "a.pdf"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if m.editCaption != "<b>Олена</b>" || !m.captionHTML {
		t.Fatalf("caption %q html=%v", m.editCaption, m.captionHTML)
	}
	if msg.TgMessageID != 601 || msg.Text != "" {
		t.Fatalf("message %+v", msg)
	}
}

// fileRepo serves empty files for SendCrmFiles.
type fileRepo struct{ *editRepo }

func (r *fileRepo) DownloadFile(primitive.ObjectID) (string, entity.FileMetadata, io.ReadCloser, error) {
	return "a.pdf", entity.FileMetadata{MIMEType: "application/pdf"}, io.NopCloser(strings.NewReader("")), nil
}

func TestEditCrmMessage(t *testing.T) {
	orig := managerMsg("old")
	orig.AuthorName = "Олена"
	repo, m := newEditRepo(orig), &editMessenger{}
	c := newEditCore(repo, m)

	got, err := c.EditCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), "new & better", "op-2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.editedID != 77 || m.editText != "<b>Олена</b>\nnew &amp; better" {
		t.Fatalf("edited %d with %q", m.editedID, m.editText)
	}
	if got.Text != "new & better" || got.PreviousText != "old" || got.OriginalText != "old" || got.EditedAt == nil || got.EditedBy != "op-2" {
		t.Fatalf("stored %+v", got)
	}
}

func TestEditCrmMessageRefusals(t *testing.T) {
	client := managerMsg("hi")
	client.Sender, client.Direction = "user", "incoming"
	multipart := managerMsg("long")
	multipart.TgMessageIDs = []int64{77, 78}
	unknown := managerMsg("old")
	unknown.TgMessageID = 0
	deleted := managerMsg("gone")
	now := time.Now()
	deleted.DeletedAt = &now
	ok := managerMsg("ok")

	repo := newEditRepo(client, multipart, unknown, deleted, ok)
	c := newEditCore(repo, &editMessenger{})

	tests := []struct {
		name     string
		platform string
		userID   string
		id       string
		text     string
		want     *entity.CrmError
	}{
		{"client message", entity.PlatformTelegram, "42", client.ID.Hex(), "x", entity.ErrMessageNotEditable},
		{"multipart", entity.PlatformTelegram, "42", multipart.ID.Hex(), "x", entity.ErrEditMultipart},
		{"no telegram id", entity.PlatformTelegram, "42", unknown.ID.Hex(), "x", entity.ErrTgMessageUnknown},
		{"deleted", entity.PlatformTelegram, "42", deleted.ID.Hex(), "x", entity.ErrMessageDeleted},
		{"other chat", entity.PlatformTelegram, "43", ok.ID.Hex(), "x", entity.ErrMessageNotFound},
		{"bad id", entity.PlatformTelegram, "42", "nope", "x", entity.ErrMessageNotFound},
		{"instagram", entity.PlatformInstagram, "42", ok.ID.Hex(), "x", entity.ErrEditNotSupported},
		{"empty text", entity.PlatformTelegram, "42", ok.ID.Hex(), "", entity.ErrTextRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.EditCrmMessage(tt.platform, tt.userID, "", tt.id, tt.text, "", nil)
			wantCrmError(t, err, tt.want)
		})
	}
}

func TestEditCrmMessageTelegramRefusalKeepsStore(t *testing.T) {
	orig := managerMsg("old")
	repo := newEditRepo(orig)
	c := newEditCore(repo, &editMessenger{err: fmt.Errorf("%w: message can't be edited", entity.ErrTgEditForbidden)})

	_, err := c.EditCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), "new", "", nil)
	wantCrmError(t, err, entity.ErrTgEditForbidden)
	if repo.msgs[orig.ID].Text != "old" || repo.msgs[orig.ID].EditedAt != nil {
		t.Fatal("a refused edit must not change the stored message")
	}
}

func TestEditCrmMessageCaption(t *testing.T) {
	orig := managerMsg("caption")
	orig.Attachments = []entity.Attachment{{FileID: primitive.NewObjectID(), Filename: "a.pdf"}}
	m := &editMessenger{}
	c := newEditCore(newEditRepo(orig), m)

	if _, err := c.EditCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	if m.editedID != 77 || m.editCaption != "" || m.captionHTML {
		t.Fatalf("caption edit id=%d %q html=%v", m.editedID, m.editCaption, m.captionHTML)
	}
}

func TestDeleteCrmMessage(t *testing.T) {
	orig := managerMsg("bye")
	orig.TgMessageIDs = []int64{77, 78}
	repo, m := newEditRepo(orig), &editMessenger{}
	c := newEditCore(repo, m)

	got, err := c.DeleteCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), "op-3")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.deleted) != 2 {
		t.Fatalf("deleted %v, want both parts", m.deleted)
	}
	if got.DeletedAt == nil || got.DeletedBy != "op-3" || got.Text != "bye" {
		t.Fatalf("stored %+v", got)
	}

	// Repeating is idempotent and does not touch Telegram again.
	m.deleted = nil
	if _, err := c.DeleteCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), ""); err != nil || m.deleted != nil {
		t.Fatalf("repeat delete: err=%v deleted=%v", err, m.deleted)
	}
}

func TestDeleteCrmMessageRefused(t *testing.T) {
	orig := managerMsg("old")
	repo := newEditRepo(orig)
	c := newEditCore(repo, &editMessenger{err: fmt.Errorf("%w: message can't be deleted for everyone", entity.ErrTgDeleteForbidden)})

	_, err := c.DeleteCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), "")
	wantCrmError(t, err, entity.ErrTgDeleteForbidden)
	if repo.msgs[orig.ID].DeletedAt != nil {
		t.Fatal("a refused delete must not mark the message")
	}
}

func TestDeleteCrmMessageAlreadyGone(t *testing.T) {
	orig := managerMsg("old")
	repo := newEditRepo(orig)
	c := newEditCore(repo, &editMessenger{err: fmt.Errorf("%w: message to delete not found", entity.ErrTgMessageGone)})

	if _, err := c.DeleteCrmMessage(entity.PlatformTelegram, "42", "", orig.ID.Hex(), ""); err != nil {
		t.Fatal(err)
	}
	if repo.msgs[orig.ID].DeletedAt == nil {
		t.Fatal("a message gone from Telegram must still be marked deleted")
	}
}
