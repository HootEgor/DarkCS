package core

import (
	"log/slog"
	"strconv"
	"sync"
	"time"

	"DarkCS/entity"
)

// chatUsers holds the users and Telegram Business profiles behind a chat list, loaded in
// a few queries instead of one lookup per chat. When a query fails it falls back to the
// lookup per chat, so a list is never left without names.
type chatUsers struct {
	core      *Core
	fallback  bool
	telegram  map[int64]*entity.User
	instagram map[string]*entity.User
	phone     map[string]*entity.User
	contacts  map[string]*entity.BusinessContact
}

// loadChatUsers loads, by platform, the users of every person chat in summaries and the
// cached profiles of the Business clients. Group chats need neither.
func (c *Core) loadChatUsers(summaries []entity.ChatSummary) *chatUsers {
	u := &chatUsers{
		core:      c,
		telegram:  make(map[int64]*entity.User),
		instagram: make(map[string]*entity.User),
		phone:     make(map[string]*entity.User),
		contacts:  make(map[string]*entity.BusinessContact),
	}
	if c.repo == nil {
		u.fallback = true
		return u
	}

	var telegramIDs []int64
	var instagramIDs, phones, businessIDs []string
	seen := make(map[string]bool)
	for _, s := range summaries {
		key := s.Platform + ":" + s.UserID
		if seen[key] {
			continue
		}
		seen[key] = true
		switch s.Platform {
		case entity.PlatformTelegram, entity.PlatformTelegramBusiness:
			if id, _ := strconv.ParseInt(s.UserID, 10, 64); id != 0 {
				telegramIDs = append(telegramIDs, id)
			}
			if s.Platform == entity.PlatformTelegramBusiness {
				businessIDs = append(businessIDs, s.UserID)
			}
		case entity.PlatformInstagram:
			instagramIDs = append(instagramIDs, s.UserID)
		case entity.PlatformWhatsApp:
			phones = append(phones, s.UserID)
		}
	}

	fail := func(what string, err error) *chatUsers {
		c.log.Error("chat list: batch lookup failed, looking up per chat",
			slog.String("lookup", what),
			slog.String("error", err.Error()),
		)
		u.fallback = true
		return u
	}

	byTelegram, err := c.repo.GetUsersByTelegramIDs(telegramIDs)
	if err != nil {
		return fail("telegram users", err)
	}
	for i := range byTelegram {
		u.telegram[byTelegram[i].TelegramId] = &byTelegram[i]
	}

	byInstagram, err := c.repo.GetUsersByInstagramIDs(instagramIDs)
	if err != nil {
		return fail("instagram users", err)
	}
	for i := range byInstagram {
		u.instagram[byInstagram[i].InstagramId] = &byInstagram[i]
	}

	byPhone, err := c.repo.GetUsersByPhones(phones)
	if err != nil {
		return fail("whatsapp users", err)
	}
	for i := range byPhone {
		u.phone[byPhone[i].Phone] = &byPhone[i]
	}

	contacts, err := c.repo.GetBusinessContacts(businessIDs)
	if err != nil {
		return fail("business contacts", err)
	}
	for i := range contacts {
		u.contacts[contacts[i].UserID] = &contacts[i]
	}
	return u
}

// user returns the user of a person chat, or nil. Same matching as lookupUserByPlatform.
func (u *chatUsers) user(platform, userID string) *entity.User {
	if u.fallback {
		return u.core.lookupUserByPlatform(platform, userID)
	}
	switch platform {
	case entity.PlatformTelegram, entity.PlatformTelegramBusiness:
		id, _ := strconv.ParseInt(userID, 10, 64)
		return u.telegram[id]
	case entity.PlatformInstagram:
		return u.instagram[userID]
	case entity.PlatformWhatsApp:
		return u.phone[entity.NormalizePhone(userID)]
	}
	return nil
}

// contact returns the cached Telegram profile of a Business client, or nil.
func (u *chatUsers) contact(userID string) *entity.BusinessContact {
	if u.fallback {
		return u.core.businessContact(userID)
	}
	return u.contacts[userID]
}

// chatListTTL bounds how long a cached chat list is served without a summary change:
// names and group titles can change without a new message.
const chatListTTL = 30 * time.Second

// chatListCache holds the last named chat list built from the stored summaries, with the
// summary version it was built at. Unread counts are per user and never cached.
type chatListCache struct {
	mu      sync.Mutex
	version int64
	at      time.Time
	list    []entity.ChatSummary
}

// get returns the cached list when it was built at version and is younger than the TTL.
// Callers must not modify it.
func (cl *chatListCache) get(version int64) ([]entity.ChatSummary, bool) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.list == nil || cl.version != version || time.Since(cl.at) > chatListTTL {
		return nil, false
	}
	return cl.list, true
}

func (cl *chatListCache) put(version int64, list []entity.ChatSummary) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	cl.version, cl.at, cl.list = version, time.Now(), list
}
