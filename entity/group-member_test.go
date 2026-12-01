package entity

import (
	"errors"
	"testing"
)

func TestValidateMentions(t *testing.T) {
	// "Привіт" is 6 UTF-16 units; the emoji takes 2.
	text := "Привіт @ivan_p і Олена 👋 @x"
	tests := []struct {
		name     string
		mentions []Mention
		wantErr  bool
	}{
		{"none", nil, false},
		{"username", []Mention{{Offset: 7, Length: 7}}, false},
		{"text mention", []Mention{{Offset: 17, Length: 5, UserID: 42}}, false},
		{"both sorted", []Mention{{Offset: 7, Length: 7}, {Offset: 17, Length: 5, UserID: 42}}, false},
		{"not sorted", []Mention{{Offset: 17, Length: 5, UserID: 42}, {Offset: 7, Length: 7}}, true},
		{"overlap", []Mention{{Offset: 7, Length: 7, UserID: 1}, {Offset: 10, Length: 2, UserID: 2}}, true},
		{"out of text", []Mention{{Offset: 20, Length: 50, UserID: 1}}, true},
		{"zero length", []Mention{{Offset: 7, Length: 0, UserID: 1}}, true},
		{"username span is not a username", []Mention{{Offset: 0, Length: 6}}, true},
		{"username too short", []Mention{{Offset: 26, Length: 2}}, true},
		{"negative user", []Mention{{Offset: 0, Length: 6, UserID: -1}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateMentions(text, tt.mentions)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateMentions() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrInvalidMention) {
				t.Fatalf("error %v is not ErrInvalidMention", err)
			}
		})
	}
}
