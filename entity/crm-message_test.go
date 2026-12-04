package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSignedTelegramHTML(t *testing.T) {
	if got := SignedTelegramHTML("A<B>", "x & <i>y</i>"); got != "<b>A&lt;B&gt;</b>\nx &amp; &lt;i&gt;y&lt;/i&gt;" {
		t.Fatalf("got %q", got)
	}
	if got := SignedTelegramHTML("Олена", ""); got != "<b>Олена</b>" {
		t.Fatalf("empty text: got %q", got)
	}
}

func TestSignMentionsShiftsOffsets(t *testing.T) {
	text := "Hi @ivan_p"
	full, shifted, bold := SignMentions("Олена😀", text, []Mention{{Offset: 3, Length: 7}})
	// "Олена😀" is 5 + 2 UTF-16 units; +1 for the newline.
	if bold != 7 || shifted[0].Offset != 11 || full != "Олена😀\nHi @ivan_p" {
		t.Fatalf("full=%q bold=%d shifted=%+v", full, bold, shifted)
	}
	if err := ValidateMentions(full, shifted); err != nil {
		t.Fatal(err)
	}
	if _, m, b := SignMentions("", text, []Mention{{Offset: 3, Length: 7}}); b != 0 || m[0].Offset != 3 {
		t.Fatal("unsigned mentions must stay as they are")
	}
}

func TestNormalizeAuthorName(t *testing.T) {
	if got := NormalizeAuthorName("  Олена \n Коваль "); got != "Олена Коваль" {
		t.Fatalf("got %q", got)
	}
	if got := NormalizeAuthorName(strings.Repeat("я", 100)); len([]rune(got)) != MaxAuthorNameLength {
		t.Fatalf("len = %d", len([]rune(got)))
	}
}

func TestCrmErrorWrapping(t *testing.T) {
	err := fmt.Errorf("edit: %w", fmt.Errorf("%w: Bad Request: message can't be edited", ErrTgEditForbidden))
	ce, ok := IsCrmError(err)
	if !ok || ce.Code != "tg_edit_forbidden" || !errors.Is(err, ErrTgEditForbidden) {
		t.Fatalf("IsCrmError = %v, %v", ce, ok)
	}
}
