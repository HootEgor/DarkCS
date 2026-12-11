# CRM: editing, deleting and signing manager messages

Contract for the CRM frontend (Comex). Applies to Telegram chats: `telegram` (bot chats),
`telegram_business` (premium accounts) and `telegram_group` (groups / forum topics).
All paths are under `/api/v1/crm`, with the usual CRM API key. `?channel=` addresses the
chat exactly as for `/send` (business: owner id, group: topic id).

## Rules

- Any manager may edit or delete any **manager** message (`sender: "manager"`) of the
  chat. Client (`user`) and `bot` messages are refused.
- The change is made in Telegram first. If Telegram refuses, nothing changes in the CRM
  and the error below is returned.
- **Delete** removes the message in Telegram for everyone. The CRM keeps it with its
  text: `deleted_at`, `deleted_by`.
- **Edit** keeps the old text: `previous_text` (before this edit), `original_text`
  (before the first edit), `edited_at`, `edited_by`.
- Messages sent before this release have no Telegram id in bot chats and cannot be
  changed (`tg_message_unknown`).

## Message id

Use the CRM message `id` (Mongo ObjectID hex) from the message object. Since this release
`/send` and `/send-file` return the stored message, and `new_message` for manager replies
carries the `id` too.

## Sending with a signature

`POST /chats/{platform}/{user_id}/send` — body gains `author_name` (optional):

```json
{"text": "Добрий день!", "author_name": "Олена", "mentions": []}
```

`POST /chats/{platform}/{user_id}/send-file` — multipart field `author_name` (optional).

- Telegram: the first line is the name in **bold**, then the text. With `author_name`
  the name and the text are HTML-escaped (sent literally). Without it the text goes as
  before (HTML markup allowed). For files the signature is in the caption of the first
  file, also when there is no caption.
- Instagram / WhatsApp: the name is a plain first line.
- The name is trimmed to one line, max 64 characters.
- Stored `text` is the bare text; the signature is stored in `author_name`. Edits keep
  the signature.

Response (both endpoints) — **changed**: `data` is the stored `ChatMessage` (previously
the string `"message sent"` / `"files sent"`):

```json
{"success": true, "status_message": "Success", "data": {"id": "6750...", "platform": "telegram", "user_id": "123", "direction": "outgoing", "sender": "manager", "text": "Добрий день!", "author_name": "Олена", "tg_message_id": 4567, "operator_id": "op-7", "created_at": "...", "updated_at": "..."}}
```

## Edit

`PUT /chats/{platform}/{user_id}/messages/{id}[?channel=]`, optional header `X-Operator-Id`.

```json
{"text": "Новий текст", "mentions": [{"offset": 0, "length": 7, "user_id": 123}]}
```

- `text` is required. For a file message it is the caption and may be `""`.
- `mentions`: `telegram_group` text messages only. They replace the old mentions; omit
  them and the edited message has none.
- Same text and mentions: nothing is changed, the message is returned.
- A reply longer than 4096 characters went out as several Telegram messages
  (`tg_message_ids`) and cannot be edited (`edit_multipart`), only deleted.

Response: `data` = the updated `ChatMessage`.

## Delete

`DELETE /chats/{platform}/{user_id}/messages/{id}[?channel=]`, optional header `X-Operator-Id`.

Deletes every Telegram part of the message. Repeating the call returns the already
deleted message (200). If the message is already gone from Telegram it is just marked.
Response: `data` = the deleted `ChatMessage` (`deleted_at` set, `text` kept).

## Errors

Error responses carry a `code` next to `status_message`; `status_message` is Ukrainian
text to show the manager.

```json
{"success": false, "status_message": "Telegram не дозволив видалити повідомлення: ...", "code": "tg_delete_forbidden"}
```

| HTTP | code | When |
|---|---|---|
| 400 | `text_required` | edit without `text` (or empty text of a text message) |
| 400 | `invalid_mention` | mentions don't fit the text / not a group chat |
| 403 | `message_not_editable` | client or bot message |
| 404 | `message_not_found` | no such message in this chat (id, platform, user_id, channel) |
| 409 | `message_deleted` | editing a deleted message |
| 409 | `tg_message_unknown` | message has no Telegram id (sent before this release) |
| 409 | `edit_multipart` | long reply sent in several parts |
| 409 | `tg_edit_forbidden` | Telegram refused the edit (business: only within 24 h of the client's last message) |
| 409 | `tg_delete_forbidden` | Telegram refused the deletion (older than 48 h) |
| 409 | `tg_no_rights` | business account did not grant edit/delete rights; group: bot is not admin or was removed |
| 409 | `tg_message_not_found` | edit of a message already gone from Telegram |
| 409 | `channel_unavailable` / `group_unavailable` | premium account disconnected / group not approved |
| 422 | `edit_not_supported` | Instagram / WhatsApp chat |
| 422 | `text_too_long` | over 4096 characters (caption: 1024) with the signature |
| 500 | — | other failures |

`/send` and `/send-file` now also return `code` for `invalid_mention`,
`channel_unavailable` and `group_unavailable` (same statuses as before).

`GET /business-accounts` gains `can_delete_outgoing` and `can_delete_all` (filled at the
owner's next connection update; `false` before that, so don't hide actions on it alone).

## New message fields

| Field | Meaning |
|---|---|
| `edited_at` | time of the last edit (CRM or Telegram); absent = never edited |
| `edited_by` | `X-Operator-Id` of the last CRM edit |
| `previous_text` | text before the last edit |
| `original_text` | text before the first edit |
| `deleted_at` | deletion time; absent = not deleted |
| `deleted_by` | `X-Operator-Id` of a CRM deletion |
| `author_name` | signature of a manager reply (for group member messages: the member's name, as before) |
| `tg_message_id` | Telegram id of the (first) message |
| `tg_message_ids` | all Telegram ids when the reply went out as several messages |

## WebSocket

| Event | `data` |
|---|---|
| `message_edited` | full updated `ChatMessage`; replace the message with the same `id` |
| `message_deleted` (new) | full `ChatMessage` with `deleted_at`; mark the message with the same `id` deleted |
| `messages_deleted` (unchanged) | still sent for deletions made in Telegram Business, together with one `message_deleted` per message |

# Replies with a quote, scheduled messages, reactions, read sync

Same conventions as above: paths under `/api/v1/crm`, `?channel=` addresses the chat as
for `/send`, errors carry `code` + Ukrainian `status_message`, JSON is snake_case.

## Reply with a quote

`POST /chats/{platform}/{user_id}/send` — body gains `reply_to` (optional): the `id` of a
message of the same chat (platform, user_id, channel).

```json
{"text": "Так, відправимо сьогодні", "author_name": "Олена", "reply_to": "6750a1..."}
```

`POST /chats/{platform}/{user_id}/send-file` — multipart field `reply_to` (optional); the
first file quotes the message.

- Telegram chats only (`telegram`, `telegram_business`, `telegram_group`), mentions
  allowed as before. Instagram / WhatsApp with `reply_to` → 400 `reply_not_supported`.
- The message goes out as a Telegram reply to the target. If the target is gone from
  Telegram it is still sent, as a plain message (in forum topics Telegram may refuse
  instead). A long text sent as several messages quotes with its first part only.
- A target without a Telegram id (old bot-chat client messages, imported history) is
  quoted in the CRM only; Telegram gets a plain message.

### `reply_to` on messages

`ChatMessage` gains `reply_to` (absent when the message is not a reply):

```json
"reply_to": {"id": "6750a1...", "text": "Коли буде відправка?", "sender": "user", "author_name": ""}
```

| Field | Meaning |
|---|---|
| `id` | CRM `id` of the quoted message; `""` when it is not stored (an incoming reply to a message we never saw) |
| `text` | first 200 characters of its text; for a file without caption the file name; may be `""` |
| `sender` | `"user"` (client / group member) or `"manager"` (our side: managers, business account owner, bot) |
| `author_name` | signature of a manager reply, or the group member's name; may be `""` |

Set on CRM replies sent with `reply_to` and on **incoming** Telegram replies (bot chats,
business chats, groups): the target is looked up among stored messages of the chat by its
Telegram id; when not found, `text` comes from Telegram and `id` is `""`. It is a snapshot:
later edits of the target do not change it. Incoming bot-chat messages now also keep
`tg_message_id`.

### Errors

| HTTP | code | When |
|---|---|---|
| 400 | `reply_not_supported` | `reply_to` in an Instagram / WhatsApp chat |
| 400 | `reply_target_not_found` | `reply_to` is not a message of this chat |

## Scheduled messages

A reply sent later, with the same fields as `/send`. Stored in `crm-scheduled-messages`.

### `ScheduledMessage`

```json
{
  "id": "6751...",
  "platform": "telegram_group",
  "user_id": "-1001234567890",
  "channel": "15",
  "text": "Нагадую про оплату",
  "mentions": [{"offset": 0, "length": 7, "user_id": 123}],
  "author_name": "Олена",
  "reply_to": "6750a1...",
  "send_at": "2026-12-10T09:00:00Z",
  "operator_id": "op-7",
  "status": "pending",
  "error": "",
  "sent_message_id": "",
  "created_at": "2026-12-09T15:20:11Z",
  "updated_at": "2026-12-09T15:20:11Z"
}
```

`channel`, `mentions`, `author_name`, `reply_to`, `error`, `sent_message_id` are omitted
when empty. `send_at` is UTC. `status`: `pending` → `sending` → `sent` | `failed`, or
`canceled`. `sent_message_id` is the `id` of the stored chat message once sent.

### Create

`POST /chats/{platform}/{user_id}/schedule[?channel=]`, header `X-Operator-Id`
**required** (only the author may change the message later).

```json
{"text": "Нагадую про оплату", "author_name": "Олена", "mentions": [], "reply_to": "", "send_at": "2026-12-10T11:00:00+02:00"}
```

- `text` required; `send_at` RFC3339, at least 1 minute and at most 365 days ahead.
- Checked as for `/send`: mentions only for `telegram_group`, `reply_to` only for
  Telegram chats and must exist in the chat, the chat must be reachable now (business
  account connected, group approved).

Response **201**, `data` = `ScheduledMessage`.

### List

`GET /chats/{platform}/{user_id}/scheduled[?channel=]` → `data` = the chat's **pending**
messages, soonest `send_at` first (`[]` when none). Sent, failed and canceled ones are
not listed.

### Edit

`PUT /scheduled/{id}`, header `X-Operator-Id` (must be the author).

```json
{"text": "Новий текст", "send_at": "2026-12-10T12:00:00+02:00"}
```

Each field optional, at least one: absent = unchanged. `mentions` may be sent too
(replaces the stored ones); if only `text` changes, the stored mentions must still fit
it (`invalid_mention`). Same `send_at` limits. Response: `data` = updated message.

### Cancel

`DELETE /scheduled/{id}`, header `X-Operator-Id` (must be the author). The message is
kept with `status: "canceled"`. Response: `data` = the canceled message.

### Sending

A worker checks every 20 s, so a message goes out up to ~20 s after `send_at`. It is
sent exactly like `/send` (same operator, signature, mentions, quote) and produces the
usual `new_message`; then the scheduled message becomes `sent` (with `sent_message_id`).
If sending fails (chat no longer reachable, quoted message deleted from the CRM,
Telegram error) it becomes `failed` with `error` (Ukrainian text when known). A message
interrupted by a restart while `sending` is retried after the restart (could, rarely, be
sent twice).

### Errors

| HTTP | code | When |
|---|---|---|
| 400 | `text_required` | empty text |
| 400 | `invalid_send_at` | `send_at` missing, not RFC3339, < 1 min or > 365 days ahead |
| 400 | `operator_required` | create without a valid `X-Operator-Id` |
| 400 | `invalid_mention`, `reply_not_supported`, `reply_target_not_found` | as for `/send` |
| 403 | `scheduled_not_author` | edit/cancel by another operator (or without the header) |
| 404 | `scheduled_not_found` | no such scheduled message |
| 409 | `scheduled_not_pending` | already sending, sent, failed or canceled |
| 409 | `channel_unavailable` / `group_unavailable` | chat not reachable when creating |

## Reactions

`POST /chats/{platform}/{user_id}/messages/{id}/reaction[?channel=]`, optional header
`X-Operator-Id`.

```json
{"emoji": "👍", "author_name": "Олена"}
```

- `emoji` required; `""` removes our reaction. `author_name` optional.
- Only **incoming** messages (`direction: "incoming"`) with a Telegram id, in
  `telegram` and `telegram_group` chats. The bot reacts as itself.
- Only Telegram's standard reaction emoji are accepted (👍 👎 ❤ 🔥 🥰 👏 😁 🤔 🤯 😱 🤬 😢
  🎉 🤩 🤮 💩 🙏 👌 🕊 🤡 🥱 🥴 😍 🐳 ❤‍🔥 🌚 🌭 💯 🤣 ⚡ 🍌 🏆 💔 🤨 😐 🍓 🍾 💋 🖕 😈 😴 😭 🤓
  👻 👨‍💻 👀 🎃 🙈 😇 😨 🤝 ✍ 🤗 🫡 🎅 🎄 ☃ 💅 🤪 🗿 🆒 💘 🙉 🦄 😘 💊 🙊 😎 👾 🤷‍♂ 🤷 🤷‍♀ 😡);
  others are refused by Telegram → 400 `reaction_invalid`. A group may restrict them
  further.
- `telegram_business` → 409 `reaction_business_unavailable`: the Bot API method
  `setMessageReaction` has no `business_connection_id`, so the bot cannot react as the
  business account.
- One reaction from our side per message: a new one replaces the previous one.
  Participants' reactions are mirrored separately (see below).

Response: `data` = the updated `ChatMessage`, which gains `reactions` (absent when none):

```json
"reactions": [{"emoji": "👍", "operator_id": "op-7", "author_name": "Олена", "at": "2026-12-09T15:30:00Z"}]
```

### Errors

| HTTP | code | When |
|---|---|---|
| 400 | `reaction_invalid` | Telegram refused the emoji |
| 404 | `message_not_found` | no such message in this chat |
| 409 | `reaction_business_unavailable` | Telegram Business chat |
| 409 | `message_deleted` | message deleted |
| 409 | `tg_message_unknown` | message has no Telegram id (bot-chat messages received before this release) |
| 409 | `tg_message_not_found`, `tg_no_rights`, `group_unavailable` | message gone / bot lacks rights / group not approved |
| 422 | `reaction_not_allowed` | manager, bot or other outgoing message |
| 422 | `reaction_not_supported` | Instagram / WhatsApp chat |

### Participants' reactions (read-only)

Reactions the client (private chat with the bot) or group members put on any message, ours
included, are mirrored from Telegram into two more fields of `ChatMessage` (absent when
none). `reactions` keeps its meaning (our side only), so older CRM builds are unaffected.

```json
"participant_reactions": [
  {"type": "emoji", "emoji": "👍", "user_id": 7, "author_name": "Олена К", "author_username": "olena", "at": "2026-12-11T10:00:00Z"},
  {"type": "custom_emoji", "custom_emoji_id": "5368324170671202286", "user_id": 7, "author_name": "Олена К", "at": "2026-12-11T10:00:00Z"},
  {"type": "emoji", "emoji": "🔥", "actor_chat_id": -100500, "author_name": "<group title>", "at": "2026-12-11T10:01:00Z"}
],
"reaction_counts": [{"type": "emoji", "emoji": "🔥", "count": 3}]
```

- One entry per reaction per person; a person may have several (Telegram Premium). A
  change replaces that person's whole set, removing all deletes their entries.
- `type`: `emoji`, `custom_emoji` (no glyph available to a bot, only the id) or `paid`
  (Telegram Stars). `actor_chat_id` instead of `user_id` = anonymous admin reacting as
  the group.
- `reaction_counts`: totals of anonymous reactions (Telegram's `message_reaction_count`).
- Sources: private chats with the bot; groups **only where the bot is an administrator**
  (Telegram's rule). Telegram Business chats: the Bot API has no reaction updates, so
  nothing is shown there. The group's `bot_is_admin` (`GET /crm/groups`) tells which
  groups can deliver reactions; absent = not checked yet.
- Changes arrive as the `message_reaction` WebSocket event (full message).
- **Not in the change feed.** These updates do not move `updated_at`, so
  `GET /crm/messages` (the dialog-analysis intake) never re-delivers a message because of
  a reaction.

## Read sync for Telegram Business

Nothing changes for the CRM: when a manager marks a `telegram_business` chat read (WS
client event `mark_read`), DarkCS also marks it read in Telegram for the business account
(`readBusinessMessage` on the newest incoming message covered by the receipt; Telegram
marks everything before it read). Done in the background, only for enabled connections;
needs the account's "read messages" right and a chat active in the last 24 hours —
failures are logged, never returned. Other platforms: no change.

## WebSocket (new events)

Envelope as for all events: `{"type": "...", "data": ...}`.

| Event | `data` |
|---|---|
| `scheduled_created` | `ScheduledMessage` just created |
| `scheduled_updated` | `ScheduledMessage` after an edit, or after a failed send (`status: "failed"`, `error`) |
| `scheduled_deleted` | `ScheduledMessage` canceled (`status: "canceled"`) or sent (`status: "sent"`, `sent_message_id`; the `new_message` of the chat message comes first) |
| `message_reaction` | full `ChatMessage` after a reaction changed (ours, a participant's or the anonymous totals); replace the message with the same `id` |

`new_message`, `message_edited`, `message_deleted` now carry `reply_to` / `reactions`
when present.
