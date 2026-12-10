# WhatsApp integration

Sends and receives WhatsApp messages through the Meta WhatsApp Business Cloud API.

## How a message flows

```
Send RPC ──► out.route (MSISDN → whatsapp, else sms) ──► out.queue ──► route queue
                                                                            │
                                            this service (queue worker) ◄───┘
                                            POST /{phone_number_id}/messages ──► Meta
Meta webhook ──► POST /receive/notification/{routeID}
                   ├─ statuses → StatusUpdate (by external id; failed + 131026/131047/132xxx → fallback)
                   └─ messages → sender number → profile contact → Receive (type=whatsapp,
                                route_id=routeID, source={contact_id, profile_id?}) → in.route → consumer queue
```

## Senders are profile contacts

Services address people by profile-service contact id, never by number. For every
inbound message the webhook calls profile `CreateContact` with the sender's E.164 number
(get-or-create of a standalone contact; it never creates a profile) and then
`GetByContact(contact_id)`. The notification is received with

```
source = {contact_id, profile_id (only when the contact is linked to a profile), profile_type}
```

and no number anywhere (`source.detail`, extras and logs never carry it). Whether to
create or link a profile is the consuming product's decision. Resolutions are cached in
memory for `SENDER_CONTACT_CACHE_TTL_SECONDS` (default 120), and each route resolves at
most `SENDER_CONTACT_CREATE_LIMIT_PER_MINUTE` (default 120) new senders a minute (beyond
that the delivery is answered 503 and redelivered). Contacts are only created for
authenticated deliveries: a WhatsApp webhook must be signed with the app secret, and an
Africa's Talking callback must carry the route's callback token
(`?token=`, `AFRICASTALKING_CALLBACK_TOKEN` or the route's stored `callback_token`; a
route with neither answers 503). The integration's service
account needs `contact_manage` and `profile_view` on `service_profile`. The Africa's
Talking incoming-SMS webhook works the same way.

Replies and alerts are sent to `recipient = {contact_id}` (or a profile id); routing and
this worker resolve the number through profile, including for a contact that is not
linked to any profile.

### Inbound payload

The message text is the notification `data` (text body, caption, or the title of a
button/list reply). Metadata is in the notification `payload` (persisted; extras are not):

| Key | Meaning |
|-----|---------|
| `wamid` | WhatsApp message id |
| `message_type` | `text`, `interactive`, `button`, `image`, `location`, ... |
| `timestamp` | Meta's unix timestamp (string) |
| `reply_payload` | id of the button or list row the user picked (`interactive`/`button` replies) |
| `context_wamid` | the message this one replies to |
| `profile_name` | the sender's WhatsApp display name |
| `phone_number_id` | the business phone number id that received it |
| `media_id`, `media_mime_type`, `media_filename` | attached media |
| `latitude`, `longitude` | shared location |
| `opt_out` | `opt_out` / `opt_in` when the whole text was a keyword (see below) |

The notification id is derived from the wamid, so Meta and queue redeliveries are stored once.

### Webhook answers

| Situation | Answer |
|-----------|--------|
| Signature mismatch | 401, nothing processed |
| No app secret for the route (env or stored credentials) | 503, nothing processed: unsigned deliveries are never accepted |
| Malformed JSON | 400 |
| An item without sender or id, or a number profile rejects | logged, skipped, 200 |
| Profile or the notification service unavailable (also auth failures) | the rest of the batch is processed, then 503 so Meta redelivers |
| Otherwise | 200 |

## Interactive messages

A WhatsApp notification sent without a template may carry
`payload.whatsapp_interactive` (a JSON object, or a string holding one):

```json
{"type":"button","header":"optional","body":"Get alerts?","footer":"optional",
 "buttons":[{"id":"alerts.on","title":"Yes"},{"id":"alerts.off","title":"No"}]}

{"type":"list","header":"optional","body":"Karibu! Choose:","footer":"optional","button":"Menu",
 "sections":[{"title":"optional","rows":[{"id":"menu.search","title":"Search jobs","description":"optional"}]}]}
```

The worker sends it as a Cloud API `interactive` message, enforcing Meta's limits:
1–3 buttons, button title ≤ 20; 1–10 rows in total over ≤ 10 sections, row title ≤ 24,
description ≤ 72, section title ≤ 24, list button label ≤ 20; body ≤ 1024, header and
footer ≤ 60. Over-long titles, descriptions, labels, header and footer are cut at a word
boundary with "…". Ids are never cut: a missing, duplicate or over-long id (button > 256,
row > 200), no body or a body over 1024, the wrong number of options, a list without a
button label or several sections without titles make the spec invalid, and the
notification's `data` is sent as plain text instead — nothing is dropped. Make `data` a
complete text fallback (numbered options).


## Enabling WhatsApp for a partition

1. **Outbound route** (`mode=tx`, `route_type=whatsapp`) whose `uri` is the queue this
   service subscribes to (`QUEUE_NOTIFICATION_WHATSAPP_DEQUEUE_URI`):

   ```sql
   INSERT INTO routes (id, tenant_id, partition_id, name, mode, route_type, uri, created_at, modified_at)
   VALUES ('<route-id>', '<tenant>', '<partition>', 'WhatsApp send', 'tx', 'whatsapp',
           'nats://core-queue-headless.queue-system.svc.cluster.local:4222?subject=svc.notification.integration.whatsapp.send.queue&jetstream=true',
           now(), now());
   ```

   Phone contacts are routed to this route in preference to SMS. Partitions without a
   WhatsApp route keep using SMS. A client can force a channel by setting `type`.

2. **Credentials** in the settings service, keyed by the route id (or by the
   `X-API_CONNECTION_CREDENTIALS` header if your route publisher sets one), under
   object `SETTINGS_INTEGRATION_NAME` / object id `SETTINGS_INTEGRATION_ID`:

   ```json
   {"access_token": "EAAG...", "phone_number_id": "1055...", "app_secret": "...", "verify_token": "..."}
   ```

   `app_secret` and `verify_token` can instead be set service-wide via
   `WHATSAPP_APP_SECRET` / `WHATSAPP_VERIFY_TOKEN`, and `access_token` and
   `phone_number_id` via `WHATSAPP_ACCESS_TOKEN` / `WHATSAPP_PHONE_NUMBER_ID` (both set:
   every message is sent with them, no settings lookup). A single-number deployment sets
   all four from its secret and stores nothing in the settings service. An app secret is required: a route
   with none answers every webhook delivery 503 (nothing unsigned is ever accepted;
   Meta redelivers once the secret is in place).

3. **Webhook** in Meta App Dashboard → WhatsApp → Configuration:
   callback URL `https://<host>/receive/notification/<rx-route-id>`, subscribed to the
   `messages` field. The `{routeID}` is the **inbound** route (`mode=rx`,
   `route_type=whatsapp`) whose queue your consumer application reads. Statuses arrive
   on the same webhook and resolve by the message id regardless of the route.

## Sign-in codes and deployments without SMS

Outside WhatsApp's 24-hour window only an approved template is delivered, so the
sign-in code needs a Meta **authentication** template (e.g. `stawi_login_code`, English
only, with a copy-code button). Put it on the contact verification template's
`extra.whatsapp`:

```json
{"name": "stawi_login_code", "language": "en", "languages": {"en": "en"}, "params": ["code"], "button_params": ["code"]}
```

`button_params` fills dynamic URL / copy-code buttons in order (button index 0, 1, ...),
sent as Meta expects for an authentication template's copy-code (and one-tap) button:
`{"type":"button","sub_type":"url","index":"0","parameters":[{"type":"text","text":<code>}]}`.
The core seeds this definition on `template.profilev1.contact.verification` (data
migration `20261203_whatsapp_login_code_template.sql`), and with
`PRIORITY_ROUTE_PARTITION_ID` the codes leave from the platform partition's number.

When WhatsApp cannot deliver (the number is not on WhatsApp, 131026; a free-form
message outside the 24-hour window, 131047; or a template Meta does not have approved,
is paused or disabled, or whose parameters do not match, 132000/132001/132005/132007/
132012/132015/132016; or a template the worker could not build from the payload) the
integration reports `FAILED` with `fallback_channel=sms`. The core then sends one child
notification on the next channel that can reach the person:

1. **email**, when the recipient's profile has a reachable email contact that did not opt
   out of email and the partition has an email route (not for sign-in codes, which stay
   on the phone);
2. otherwise **SMS**, when the partition has an SMS route.

The parent's failed status records `fallback_sent_on` and `fallback_notification_id`. If
no channel can carry it, the core does **not** create a fallback: the failed status gets
`delivery_error=recipient_unreachable` and `fallback_unavailable=<channels tried>`, it is
logged at warning level, and nothing is retried. If the fallback child fails too, the
parent's status gets `delivery_error=recipient_unreachable` and `fallback_failed=<channel>`.
Both cases count in `notifications_undeliverable_total` (attributes `channel`, `reason` =
`no_fallback_route` or `fallback_failed`), so monitoring can alert on messages that
reached nobody. A caller reading the status (`Status` RPC) can tell the person to add an
email address or a number that is on WhatsApp.

## Several numbers in one Meta app

One Meta app (one app secret, one access token, one WhatsApp Business Account) can hold
several phone numbers, e.g. the platform's number for sign-in codes and a product's
number for its own conversations. Meta sends every number's events to the app's **one**
webhook URL, so:

- `WHATSAPP_RECEIVE_ROUTES="<phone number id>=<rx route id>,..."`: an inbound message goes
  to the receive route of the number it was sent to (`metadata.phone_number_id`), whatever
  route id the URL names; a number not listed is dropped. Empty: the URL's route id.
- `WHATSAPP_SEND_ROUTES="<tx route id>=<phone number id>,..."`: a message sent on that
  route goes out from that number with the shared `WHATSAPP_ACCESS_TOKEN`; other routes
  use `WHATSAPP_PHONE_NUMBER_ID`.
- In the notification service, `PRIORITY_ROUTE_PARTITION_ID` names the partition whose
  send routes carry sign-in codes (`PRIORITY_TEMPLATES` sent by internal services) from
  every partition, e.g. the root partition's route bound to the platform number; a
  partition's own routes carry everything else, and a code falls back to them when the
  priority partition has no route for the channel.

Phone number ids are not secret; the token and app secret are.

## Templates

Free-form text works inside the 24-hour customer-service window. Business-initiated
messages need a Meta-approved template. Register it on the notification template:

```go
templates.Template{
    Name:     "template.profile.contact.verification",
    Language: "en",
    Bodies:   map[string]string{templates.ChannelSMS: "Code {{.code}}", templates.ChannelWhatsApp: "Code {{.code}}"},
    Extra: map[string]any{templates.ExtraWhatsAppKey: map[string]any{
        "name": "otp_code", "languages": map[string]any{"en": "en_US", "sw": "sw"},
        "language": "en_US", "params": []any{"code", "expiryDate"},
    }},
}
```

`params` (and optional `header_params`) list payload keys in the order of the Meta
template placeholders. The Meta language code is resolved as
`languages[notification language]` (exact, case-insensitive, then the primary subtag:
`sw-KE` → `sw`), then the fixed `language`, then `en`. A notification language the
definition does not map is never sent to Meta (Meta rejects a template language it has not
approved), so an English-only template (`"languages": {"en": "en"}`) reaches a Swahili
contact in `en`. When the extra is present the worker sends a template message;
otherwise it sends the rendered `whatsapp` (or `text`/`default`/`sms`) body as text.

## Failure handling

| Situation | Result |
|-----------|--------|
| Rate limits, 5xx, transient errors | status `UNKNOWN`, message left on the queue for redelivery |
| Recipient not on WhatsApp (131026), re-engagement required (131047), template missing, not approved, paused, disabled or mismatched (132xxx), template not buildable from the payload | `FAILED` with `fallback_channel=sms`; the notification service sends a child notification by email when the profile has one, otherwise over SMS |
| Bad parameters, auth errors | `FAILED`, no fallback; auth errors drop cached credentials and log at error level |
| User stopped marketing messages (131050) | `FAILED` with `marketing_opt_out=true`, never retried, no fallback |
| Recipient opted out on the platform (STOP) | the notification service fails it with `step=opt_out` before it reaches this worker |

## Opt-out (STOP)

Platform-wide, in the notification service. An inbound WhatsApp or SMS message from a
known contact whose **whole** text (case-insensitive, surrounding punctuation ignored) is
an opt-out keyword records an opt-out for (contact, channel); an opt-in keyword removes
it. The lists are exported by `pkg/optout` (`OptOutKeywords`, `OptInKeywords`,
`Classify`):

| | Keywords |
|-|----------|
| Opt out | `STOP`, `STOP ALL`, `UNSUBSCRIBE`, `OPT OUT`, `OPTOUT`, `ACHA`, `SITISHA`, `KOMESHA` |
| Opt in | `START`, `UNSTOP`, `RESUME`, `ENDELEA`, `REJEA` |

`CANCEL`, `END` and `QUIT` are deliberately not keywords: they occur naturally in a
conversation. The opt-out is global (not per partition). The keyword message still reaches
the consumer, with `payload.opt_out` set, so it can confirm.

Who can change an opt-out: only a **provider integration** (its service account is in
`INBOUND_PROVIDER_SERVICES`, by `service_name` claim or client id, and it is an internal
system caller), for a message whose `route_id` is a live receive route (`rx`/`trx`) of the
message's channel that the caller can see. Anyone else who can call `Receive` (it needs
only `notification_send`) stores the message, but its text changes nothing. Only typed
text counts (WhatsApp `message_type` must be `text`), and a redelivered keyword message
already stored is not applied again (a STOP redelivered after a later START does not undo
it; two different STOP/START messages are applied in the order they arrive).

When routing a send, a channel the recipient's contact opted out of is skipped: a
profile-addressed or contact-addressed send falls back to the next channel (WhatsApp →
SMS, or another contact). A send forced onto that channel (explicit `type` or route), or
one with no channel left, fails with status extra `step=opt_out`, without fallback.

Exceptions:

- **One reply** to the contact's own message: a notification whose `parent_id` is an
  inbound message the same contact sent on that channel less than 24 hours ago, that is
  the STOP itself or was sent after it, sent from the partition that owns the receive
  route the message arrived on, and that is the first (lowest id) reply to it. That is the
  STOP confirmation, or one answer to a message the person chose to send later; further
  replies to the same message stay blocked.
- **Sign-in codes**: a send of a `PRIORITY_TEMPLATES` template (the contact verification
  code) by an internal service ignores opt-outs, so STOP never locks anyone out of their
  account. The decision is recorded on the notification (`opt_out_exempt`) at send time.

Profile's per-contact `NO_CONTACT` communication level keeps being honoured too.
