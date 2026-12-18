# Chat integration

Makes Stawi chat a notification channel.

```
Send RPC ──► route (type chat, tx) ──► TX_QUEUE_URI ──► this service
                                         CreateRoom(BOT, [profile]) ─► SendEvent(TEXT, deterministic id) ─► StatusUpdate
person writes in the bot room ──► chat RoomEventPublishedFact ──► INBOUND_QUEUE_URI ──► this service
                                         TEXT only ─► Receive(type=chat, route_id=RX_ROUTE_ID) ─► consuming service
```

Outbound: the bot room is the service's private room with one person; chat resolves or
creates it, and the id is cached (LRU, `ROOM_CACHE_SIZE`). The chat event id is derived
from the notification id, so a redelivered notification never posts twice. The tail of that id is an HMAC-SHA256
under `CHAT_EVENT_ID_SECRET`, so nobody can predict the id a reply will get and post it
first (chat drops an id it has already seen, in any room).

`CHAT_EVENT_ID_SECRET`: generate with `openssl rand -base64 48`, keep it in the secret
store, give every replica the same value, never log it. Changing it changes the id of
every reply, so a reply being redelivered at that moment can be posted twice.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `CHAT_SERVICE_URI` | `127.0.0.1:7005` | Stawi chat service |
| `CHAT_HTTP_TIMEOUT` | `10s` | Timeout of the chat client |
| `NOTIFICATION_SERVICE_URI` | `127.0.0.1:7005` | Notification service (status updates, inbound) |
| `TX_ROUTE_ID` | required | Send route served, e.g. `overdo-chat` |
| `TX_QUEUE_URI` | required | The route's queue |
| `RX_ROUTE_ID` | required | Receive route for replies, e.g. `overdo-in` |
| `INBOUND_QUEUE_URI` | required | Subject chat publishes bot-room messages to |
| `CHAT_EVENT_ID_SECRET` | required | Key (at least 32 bytes) for the chat event ids of replies; same on every replica |
| `BOT_ROOM_NAME` | `Overdo` | Name of the private room |
| `ROOM_CACHE_SIZE` | `100000` | Profile to room id cache size |

`mem://` queues are refused when `SERVICE_ENVIRONMENT` is `staging` or `production`.

## Permissions

On chat the service account needs `room_create`, `room_view`, `stawi_room_resolve`,
`event_send` and `stawi_card_post`. On the notification service it needs
`notification_send` (inbound `Receive`) and `notification_status_update`
(`StatusUpdate`). Inbound notification ids are valid xids derived from the chat event id,
because the notification service deduplicates a repeated id only when it is a valid xid.
Text over chat's 10,000 character limit is refused by chat and reported as failed.
