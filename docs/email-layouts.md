# Email layouts

Every HTML email a partition sends is placed in that partition's **layout**: an
HTML document with one content slot, `{{.Content}}`, where the template's
rendered html body goes. A partition admin sets the layout once (logo, colour,
footer, links) and every template's html body only carries its own content.

Nothing is required: a built-in platform layout (a centred, responsive,
email-safe table) is used until a partition sets its own.

## One-call setup

Brand variables alone are a complete setup: with no `html`, the platform layout
is used with your brand.

```bash
curl -X PUT https://api.<zone>/notification/layout \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{
        "brand": {
          "name": "Stawi CV",
          "logo_url": "https://cdn.stawi.org/brand/stawi-cv-logo.png",
          "primary_color": "#0b8457",
          "footer_address": "Stawi, Nairobi, Kenya",
          "unsubscribe_url": "https://stawi.org/account/notifications",
          "help_url": "mailto:help@stawi.org"
        },
        "text_footer": "{{.Brand.Name}} · {{.Brand.HelpURL}}"
      }'
```

The layout applies to the caller's partition (an internal service names the
partition with the `X-Tenant-Id` / `X-Partition-Id` headers, as for every other
call) and to its descendant partitions that have no layout of their own.

## Which layout is used

For a notification sent in partition P:

1. P's own layout;
2. else the nearest ancestor partition's layout, up to the tenant's root
   partition (never a partition of another tenant);
3. else the platform layout (`EMAIL_LAYOUT_DEFAULT_ENABLED=false` turns it off,
   and html bodies are then sent exactly as rendered).

Deleting P's layout falls back the same way.

What is wrapped:

- the `html` body of a template is placed in the slot as trusted HTML (it was
  rendered with html/template already);
- an `html` body that is already a full document (a doctype, `<html>` or
  `<body>`) is sent unchanged, text part included, and logged once per process,
  so existing full-document templates keep sending exactly as before;
- a template whose `extra` has `"layout": "none"` is never wrapped;
- the layout's `text_header` / `text_footer` go around the `text` body of email
  notifications only; SMS, WhatsApp and other bodies are never changed;
- pre-rendered messages (`Notification.data`, no template) are not wrapped.

Resolved layouts are cached per partition (`EMAIL_LAYOUT_CACHE_TTL`, default
2m). A change applies at once on the replica that made it; other replicas pick
it up within the TTL.

## Writing a layout

A layout is an [html/template](https://pkg.go.dev/html/template) with:

| Variable | Value |
|----------|-------|
| `{{.Content}}` | the rendered body; required exactly once, at the top level (not inside `if`/`range`/`with`) |
| `{{.Brand.Name}}`, `{{.Brand.LogoURL}}`, `{{.Brand.PrimaryColor}}`, `{{.Brand.FooterAddress}}`, `{{.Brand.UnsubscribeURL}}`, `{{.Brand.HelpURL}}` | the brand variables saved with the layout |
| `{{.Subject}}` | the rendered subject |
| `{{.Year}}` | the current year |

Rules, checked on save (every problem is reported in `problems`):

- it must parse and render; unknown variables are errors;
- no `<script>`, `<iframe>`, `<frame>`, `<form>` or form controls, `<object>`,
  `<embed>`, `<applet>`, `<base>`, `<link>`, `<noscript>`, `<svg>` or `<math>`, no `on*` event
  handlers, no `javascript:`/`vbscript:`/`data:` URLs (a base64 PNG/GIF/JPEG/WebP
  `<img src>` is allowed), no `expression()`, `@import` or `behavior` in CSS, no
  `<meta http-equiv="refresh">`;
- inline `style` attributes and `<style>` blocks are allowed;
- at most 64 KiB (Gmail clips messages over ~100 KiB); text header and footer
  at most 2 KiB each;
- brand: `primary_color` is `#rgb` or `#rrggbb`; `logo_url` is an absolute https
  URL; `unsubscribe_url` and `help_url` are absolute http(s) or mailto URLs.

### Example layout

```html
<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Subject}}</title>
</head>
<body style="margin:0;padding:0;background-color:#f4f5f7;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background-color:#f4f5f7;">
<tr><td align="center" style="padding:24px 8px;">
  <table role="presentation" width="600" cellpadding="0" cellspacing="0"
         style="width:600px;max-width:600px;background-color:#ffffff;border-top:4px solid {{.Brand.PrimaryColor}};">
    <tr><td style="padding:24px 32px 8px 32px;">
      <img src="{{.Brand.LogoURL}}" alt="{{.Brand.Name}}" height="40" style="display:block;height:40px;">
    </td></tr>
    <tr><td style="padding:8px 32px 24px 32px;font-family:Arial,Helvetica,sans-serif;font-size:15px;line-height:1.5;color:#202124;">
      {{.Content}}
    </td></tr>
    <tr><td style="padding:16px 32px;border-top:1px solid #e8eaed;font-family:Arial,Helvetica,sans-serif;font-size:12px;color:#5f6368;">
      {{.Brand.FooterAddress}} &middot;
      <a href="{{.Brand.HelpURL}}" style="color:#5f6368;">Help</a> &middot;
      <a href="{{.Brand.UnsubscribeURL}}" style="color:#5f6368;">Unsubscribe</a>
    </td></tr>
  </table>
</td></tr>
</table>
</body>
</html>
```

The platform layout is
[`pkg/templating/default_layout.html`](../pkg/templating/default_layout.html).

## API

JSON over HTTP on the notification service (`api.<zone>/notification/...`),
behind the same bearer authentication and partition access check as the
Connect API. Changes need **`layout_manage`** (granted to the owner, admin and
service roles); reads and previews need `layout_manage` or `template_view`.

| Method and path | Body | Result |
|-----------------|------|--------|
| `GET /layout` | | the layout in force: `source` (`partition`, `inherited`, `default` or `none`), `partition_id`, `version`, `author`, `created_at`, `html`, `text_header`, `text_footer`, `brand` |
| `PUT /layout` | `{html?, text_header?, text_footer?, brand?}` | stores the next version and makes it the partition's layout; returns the layout in force |
| `POST /layout/preview` | `{layout?, html?, text?, subject?, payload?}` | `{html, text, subject, wrapped}`: the sample bodies rendered against `payload` and placed in `layout` (default: the layout in force); nothing is stored |
| `GET /layout/versions?limit=50` | | `{versions: [{version, action, source_version, author, created_at, html, ...}]}`, newest first |
| `POST /layout/rollback` | `{version}` | stores a copy of that version as the next version |
| `DELETE /layout` | | records a delete; the partition falls back to its parent's layout or the platform layout; returns the layout now in force |

Errors are `{code, message, problems?}` with HTTP 400 (invalid, with one
`{field, message}` per problem), 403, 404, 409 (a concurrent change took the
version: retry) or 412 (rolling back to a version that no longer validates).
Unknown fields are refused, so a misspelt brand variable is reported.

Every change appends a version (saves, rollbacks and deletes alike) recording
who made it and when; versions are never edited or removed. Each change is also
logged (`audit=email_layout`) with the action, version, author and partition.

### Connect API (planned)

The Go server uses the generated code published to the Buf registry at release,
so new RPCs cannot be served in the change that adds them to the proto. The
HTTP API above is the first step; the same operations will be added to
`NotificationService` after a release publishes them:

```proto
rpc LayoutGet(LayoutGetRequest) returns (LayoutGetResponse);              // template_view | layout_manage
rpc LayoutSave(LayoutSaveRequest) returns (LayoutSaveResponse);           // layout_manage
rpc LayoutPreview(LayoutPreviewRequest) returns (LayoutPreviewResponse);  // template_view | layout_manage
rpc LayoutVersions(LayoutVersionsRequest) returns (LayoutVersionsResponse);
rpc LayoutRollback(LayoutRollbackRequest) returns (LayoutRollbackResponse);
rpc LayoutDelete(LayoutDeleteRequest) returns (LayoutDeleteResponse);

message LayoutBrand { string name = 1; string logo_url = 2; string primary_color = 3;
  string footer_address = 4; string unsubscribe_url = 5; string help_url = 6; }
message Layout { string html = 1; string text_header = 2; string text_footer = 3; LayoutBrand brand = 4; }
message LayoutVersion { int32 version = 1; string action = 2; int32 source_version = 3;
  string author = 4; google.protobuf.Timestamp created_at = 5; Layout layout = 6; }
message LayoutGetResponse { string source = 1; string partition_id = 2; LayoutVersion data = 3; }
```

The field names match the JSON above, so moving a client from HTTP to Connect
JSON changes only the paths.
