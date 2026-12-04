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
