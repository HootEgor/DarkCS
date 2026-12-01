# CRM: Telegram groups and forum topics

This is the specification for the CRM frontend. The backend is already implemented. It builds on the multi-channel chats in `crm-telegram-business.md`.

## 1. What it does

An admin adds our user bot to a Telegram group, usually a **forum** (a group with topics). The bot mirrors every message to the CRM, and managers reply from the CRM. The bot posts the reply into the same topic.

These chats are **human-only**, the same as premium chats:
- there is no AI, no menu and no registration;
- the bot never answers by itself.

**Each forum topic is a separate CRM chat.** A group without topics is a single chat.

Anyone can add a bot to a group, so a new group is **pending** until a manager approves it in the CRM. Nothing is stored before approval. On reject the bot leaves the group. If someone adds the bot back later, it leaves again at once.

## 2. Chat identity

| | `platform` | `user_id` | `channel` |
|---|---|---|---|
| Forum topic | `telegram_group` | group chat id, e.g. `"-1001234567890"` | topic id, e.g. `"42"` |
| Forum General topic | `telegram_group` | group chat id | `"1"` |
| Group without topics | `telegram_group` | group chat id | absent |

- `user_id` is negative. URL-encoding is not needed, but keep it as a string.
- Always send `channel` back (`?channel=` or WS data), as for business chats.

## 3. API

All routes need the `crm` scope.

### 3.1 `GET /api/v1/crm/chats`

For group chats:

| Field | Value |
|---|---|
| `user_name` | Group title |
| `messenger_name` | Empty |
| `channel_name` | Topic name. `"General"` for topic 1, or `"Тема #<id>"` when the name is unknown (see 3.5). |
| `contact_key` | `telegram_group:<chat id>`. All topics of one group fall under one contact, so the existing channel picker lists the topics. |

### 3.2 Messages

Group messages carry the author (absent on manager replies):

| Field | Meaning |
|---|---|
| `author_id` | Telegram user id. For anonymous admins or channel posts it is the sender chat id. |
| `author_name` | Telegram display name (first and last name, or the chat title for anonymous admins). |
| `author_username` | `@username` without `@`. May be empty. |

Every message written in the group is `direction: "incoming"`, `sender: "user"`, **staff included**. Only replies sent from the CRM are `outgoing` / `manager`. Show `author_name` or `author_username` on each incoming bubble, and add a setting or toggle to switch between them.

Messages, sending and sending files use the existing routes with `?channel=`:

```
GET  /api/v1/crm/chats/telegram_group/-1001234567890/messages?channel=42
POST /api/v1/crm/chats/telegram_group/-1001234567890/send?channel=42         {"text": "..."}
POST /api/v1/crm/chats/telegram_group/-1001234567890/send-file?channel=42    multipart
```

A send returns **HTTP 409** when the group is not approved, the bot was removed, or the bot may not post in the group. The `status_message` is `telegram group is not approved, the bot was removed or cannot post there`.

History import is not available for groups (`history-status` returns `importable: false`).

### 3.3 Groups review (new)

```
GET  /api/v1/crm/groups?status=pending|approved|rejected|left      (no status = all)
POST /api/v1/crm/groups/{chat_id}/approve
POST /api/v1/crm/groups/{chat_id}/reject
```

`TelegramGroup`:

```json
{
  "chat_id": -1001234567890,
  "title": "Дилери PL",
  "username": "",
  "is_forum": true,
  "status": "pending",
  "can_post": true,
  "added_by_id": 5551112222,
  "added_by_name": "Олена К",
  "reviewed_by": "manager1",
  "reviewed_at": "2026-10-07T10:00:00Z",
  "member_count": 37,
  "members_synced_at": "2026-12-01T12:00:00Z",
  "created_at": "2026-10-07T09:58:00Z",
  "updated_at": "2026-10-07T10:00:00Z"
}
```

- `approve` and `reject` return the updated group, or 404 for an unknown `chat_id`.
- `left` means the bot was removed from the group. Adding it again makes the group `pending` again.
- `member_count` and `members_synced_at` appear once the member list (3.6) has been opened.

### 3.4 WebSocket

New event `group_updated`, whose `data` is a `TelegramGroup`. It is sent when the bot is added, approved, rejected, removed or migrated. Use it to show a "pending groups" badge.

`new_message` and `message_edited` work as before for group chats.

### 3.5 Topic names

```
GET /api/v1/crm/groups/{chat_id}/topics                       → [{chat_id, thread_id, name, closed, updated_at}]
PUT /api/v1/crm/groups/{chat_id}/topics/{thread_id}           {"name": "..."}
```

The Bot API cannot list a forum's topics. The bot learns a name when a topic is created or renamed while it is in the group. For topics that existed before the bot joined, the name is learned from the first ordinary message written there afterwards: Telegram attaches the topic's creation message to it. This gives the original name; a later rename in Telegram updates it. Until then, or if the topic was renamed before the bot joined, it shows `"Тема #<id>"` or the old name, and a manager can set it with `PUT`. `closed` reflects closing or reopening a topic in Telegram.

### 3.6 Members and profiles (new)

The Bot API **cannot list all members** of a group. The list is a registry the backend builds itself:

- **admins**: pulled from Telegram (`getChatAdministrators`) when the list is opened, at most every 10 minutes per group;
- **everyone the bot has seen**: authors of messages, people who joined or left (service messages), and `chat_member` updates (joins, leaves, bans, promotions; Telegram sends those only when the bot is a group **admin**).

`total_count` is the real number of members from Telegram (`getChatMemberCount`), so the UI can show "showing 12 of 37". Members are recorded while the group is `pending` too, so the list is ready on approval. Members the bot has never seen (joined before the bot and silent since) are not in the list.

```
GET /api/v1/crm/groups/{chat_id}/members[?include_left=true]
GET /api/v1/crm/groups/{chat_id}/members/{member_id}           (member_id = Telegram user id)
```

`404` for an unknown group, or (profile) for a user the bot never saw in this group.

**List**: members still in the group (`status: "member"`), admins first, then by the latest message. `?include_left=true` also returns `left` / `kicked`.

```json
{
  "chat_id": -1001234567890,
  "total_count": 37,
  "known_count": 12,
  "synced_at": "2026-12-01T12:00:00Z",
  "members": [
    {
      "chat_id": -1001234567890,
      "user_id": 5551112222,
      "first_name": "Олена",
      "last_name": "К",
      "username": "olena_k",
      "role": "admin",
      "is_owner": true,
      "custom_title": "Власник",
      "status": "member",
      "last_message_at": "2026-12-01T11:40:00Z",
      "joined_at": "2026-10-07T09:58:00Z",
      "first_seen_at": "2026-10-07T09:58:00Z",
      "updated_at": "2026-12-01T11:40:00Z",
      "photo_url": "/crm/files/6750c0...e1?expires=1764590400&sig=9f2c..."
    },
    {
      "chat_id": -1001234567890,
      "user_id": 7770001111,
      "first_name": "Іван",
      "role": "member",
      "status": "member",
      "last_message_at": "2026-11-30T16:05:00Z",
      "first_seen_at": "2026-11-02T08:00:00Z",
      "updated_at": "2026-11-30T16:05:00Z"
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `total_count` | Real member count from Telegram. `0` = not known yet (e.g. the bot was removed before the first sync). |
| `known_count` | Members in `members` with `status: "member"`. |
| `role` | `admin` or `member`. The owner is `admin` with `is_owner: true`. `custom_title` is the admin title set in Telegram. |
| `status` | `member` (in the group, restricted members included), `left`, `kicked` (banned). |
| `username` | Without `@`. **May be empty**: such members are mentioned by `user_id` (3.7). |
| `is_bot` | `true` for other bots in the group (our bot is never listed). |
| `last_message_at` | Last message the member wrote while the bot was in the group. Absent if never. |
| `joined_at` / `left_at` | When the bot saw the member join / leave. Often absent (joined before the bot). |
| `photo_url` | Present only once the photo was fetched (by opening the profile). |

**Profile**: the same object for one member, refreshed from Telegram on every call (role/status via `getChatMember`; photo checked at most once a day), plus `contact_key`:

```json
{
  "chat_id": -1001234567890,
  "user_id": 7770001111,
  "first_name": "Іван",
  "username": "ivan_p",
  "role": "member",
  "status": "member",
  "last_message_at": "2026-11-30T16:05:00Z",
  "first_seen_at": "2026-11-02T08:00:00Z",
  "updated_at": "2026-12-01T12:01:00Z",
  "photo_url": "/crm/files/6750c1...a3?expires=1764590460&sig=41ab...",
  "contact_key": "tg:7770001111"
}
```

- `photo_url` is a signed link to the existing file proxy, relative to `/api/v1` like attachment URLs, valid **1 hour** (re-request the list or profile to refresh). It needs no auth header, so it works in `<img src>`. Absent when the user has no photo or hides it from bots. The Telegram file URL (which contains the bot token) is never exposed: the backend copies the photo.
- `contact_key` links the member to a CRM contact the same way chats do: the registered user's UUID, else `tg:<user_id>` (the key of a direct Telegram chat with that person). Absent for bots.

The member list has no WebSocket event; reload it when the panel is opened.

### 3.7 Mentions when sending (new)

`POST /crm/chats/telegram_group/{chat_id}/send` accepts an optional `mentions` array. **Without it nothing changes**: the text is sent as before (HTML, with a plain-text fallback).

```json
POST /api/v1/crm/chats/telegram_group/-1001234567890/send?channel=42
{
  "text": "Привіт @ivan_p і Олена, замовлення готове",
  "mentions": [
    {"offset": 7,  "length": 7},
    {"offset": 17, "length": 5, "user_id": 5551112222}
  ]
}
```

| Field | Meaning |
|---|---|
| `offset`, `length` | Span of `text` in **UTF-16 code units**, i.e. plain JavaScript string indices (`text.indexOf(...)`, `str.length`). An emoji counts as 2. |
| `user_id` | Telegram user id. Sent as a `text_mention`: the span (e.g. the person's name) becomes a clickable name and the member is notified. Use it for members **without a username** (or always, if preferred). |
| no `user_id` | The span must be exactly `@username` (5–32 chars of `A–Z a–z 0–9 _`). Sent as a `mention` entity. |

Rules (a violation returns **HTTP 400** with a `status_message` starting with `invalid mention`):
- mentions are sorted by `offset`, don't overlap, lie inside the text, at most 50;
- with mentions the text is sent **as one message of at most 4096 UTF-16 units** (no splitting) and **as plain text**: Telegram doesn't allow entities together with HTML markup, so HTML typed in such a message is shown literally;
- only for `telegram_group` chats: non-empty `mentions` on other platforms return 400. An empty array is ignored.

Typing `@username` without a `mentions` entry still works: Telegram recognises it in the text itself.

Suggested frontend flow ("@" suggestions): on `@`, filter `GET .../members` by `username` / `first_name` / `last_name`; on pick, insert `@username` if the member has one, else the display name, and record `{offset, length, user_id}` for it; keep the offsets in sync while the text is edited.

The saved outgoing message (`GET .../messages`, WS `new_message`) carries the same `mentions` array, so the bubble can render them as links. Mentions inside **incoming** group messages are not extracted (only `text` is stored).

## 4. Edits, deletions, migration

- **Edits** in the group are mirrored, the same as for business chats: `edited_at`, `original_text`, and the WS `message_edited` event.
- **Deletions are not mirrored.** The Bot API does not report deletions in groups.
- **Migration:** when a plain group is upgraded to a supergroup (Telegram does this automatically, e.g. when topics are enabled), its chat id changes. The backend moves the group, its topics, members, messages and read receipts to the new id. CRM clients should reload the chat list on `group_updated`.

## 5. Telegram setup checklist (ops)

1. **Make the bot a group admin.** Otherwise, with BotFather privacy mode on (the default), it only sees commands and replies to itself. The alternative is to disable privacy mode in BotFather (`/setprivacy`), but the bot must then be removed and re-added to existing groups.
   Admin rights also make the member list complete: Telegram sends `chat_member` updates (joins, leaves, bans, promotions) only to admin bots, and hides join/leave service messages in large groups.
2. The bot needs the right to send messages. Managing topics is not needed.
3. Approve the group in the CRM. Until then nothing is stored. Topic names created meanwhile are still remembered.
4. After an approved group removes the bot and adds it back, it has to be approved again.
