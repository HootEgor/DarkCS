package bot

import (
	"testing"
	"time"

	"DarkCS/entity"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
)

func TestMemberFromChatMember(t *testing.T) {
	tests := []struct {
		name       string
		member     tgbotapi.MergedChatMember
		wantRole   string
		wantStatus string
		wantOwner  bool
	}{
		{"owner", tgbotapi.MergedChatMember{Status: "creator", CustomTitle: "CEO"}, entity.GroupRoleAdmin, entity.GroupMemberActive, true},
		{"admin", tgbotapi.MergedChatMember{Status: "administrator"}, entity.GroupRoleAdmin, entity.GroupMemberActive, false},
		{"member", tgbotapi.MergedChatMember{Status: "member"}, entity.GroupRoleMember, entity.GroupMemberActive, false},
		{"restricted in group", tgbotapi.MergedChatMember{Status: "restricted", IsMember: true}, entity.GroupRoleMember, entity.GroupMemberActive, false},
		{"restricted outside", tgbotapi.MergedChatMember{Status: "restricted"}, entity.GroupRoleMember, entity.GroupMemberLeft, false},
		{"left", tgbotapi.MergedChatMember{Status: "left"}, entity.GroupRoleMember, entity.GroupMemberLeft, false},
		{"banned", tgbotapi.MergedChatMember{Status: "kicked"}, entity.GroupRoleMember, entity.GroupMemberKicked, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.member.User = tgbotapi.User{Id: 5, FirstName: "Ivan", Username: "ivan_p"}
			u := memberFromChatMember(-100, tt.member, time.Unix(0, 0))
			if u.Role != tt.wantRole || u.Status != tt.wantStatus || u.IsOwner != tt.wantOwner {
				t.Fatalf("got role %q status %q owner %v", u.Role, u.Status, u.IsOwner)
			}
			if u.ChatID != -100 || u.UserID != 5 || u.Username != "ivan_p" {
				t.Fatalf("profile not copied: %+v", u)
			}
		})
	}
}
