# Subscribers API

Accepts both **cookie authentication** and **scoped API keys** (`Authorization: Bearer sk_...`):

- **Reads** (`GET /subscribers`, `GET /tags`, `GET /fields`): require workspace membership (cookie) or the `subscribers:read` scope (API key).
- **Writes** (`POST /subscribers`, `POST /subscribers/bulk`, `PATCH`/`DELETE /subscribers/{subscriberId}`, `POST /subscribers/import`, `PUT /subscribers/{subscriberId}/tags`): require the `subscribers.write` capability (roles `owner` and `admin`) or the `subscribers:write` scope (API key).
- **Custom field definitions** (`POST`/`PATCH`/`DELETE /fields`): cookie auth only.
- **[Waitlist](#waitlist-public)**: public, no authentication required.

## Add Subscriber

```
POST /api/v1/projects/{id}/subscribers
```

```json
{
  "email": "user@example.com",
  "name": "John Doe",
  "status": "active",
  "fields": {"plan_tier": "pro", "country": "CO"},
  "tags": ["vip", "beta"]
}
```

`status` is optional, defaults to `active`. Valid values: `active`, `pending`, `unsubscribed`. `pending` means the address registered but hasn't been confirmed; pending subscribers are excluded from broadcasts until set to `active` (there's no automatic confirmation link — activate them via [Update Subscriber](#update-subscriber) or the dashboard).

`fields` is optional — a map of [custom field](#custom-fields) values, validated against the project's field definitions. Unknown keys return `400`. `tags` is optional — an array of free-form labels (deduplicated and trimmed).

**Response** `201`

```json
{
  "id": "uuid",
  "project_id": "uuid",
  "email": "user@example.com",
  "name": "John Doe",
  "status": "active",
  "fields": {"plan_tier": "pro", "country": "CO"},
  "tags": ["vip", "beta"],
  "subscribed_at": "2026-01-01T00:00:00Z",
  "unsubscribed_at": null,
  "created_at": "2026-01-01T00:00:00Z",
  "updated_at": "2026-01-01T00:00:00Z"
}
```

Returns `409 Conflict` if the email already exists in the project, or `400` if the email format, `status`, or a custom field value fails validation.

## List Subscribers

```
GET /api/v1/projects/{id}/subscribers?limit=50&offset=0
```

Optional filters, combinable:

| Parameter | Description | Example |
|-----------|-------------|---------|
| `limit` | Page size (default `50`, max `100`) | `?limit=100` |
| `offset` | Pagination offset (default `0`) | `?offset=50` |
| `status` | Filter by status: `active`, `pending`, `unsubscribed` | `?status=active` |
| `tag` | Only subscribers carrying this tag | `?tag=vip` |
| `newsletter_id` | Only opted-in members of this [newsletter](/api/newsletters) | `?newsletter_id=...` |

**Response**

```json
{
  "subscribers": [...],
  "total": 150
}
```

`total` counts the rows matching the filters, not the whole project.

## Bulk Import

```
POST /api/v1/projects/{id}/subscribers/import
```

Imports many subscribers at once with per-row validation. Accepts both cookie auth (`subscribers.write`) and API key auth (`subscribers:write`).

### Request body

The body is a **JSON array** at the top level (not wrapped in `{ "rows": [...] }`):

```json
[
  {"email": "user1@example.com", "name": "John", "status": "active"},
  {"email": "user2@example.com", "name": "Jane"},
  {"email": "BAD", "name": "Junk"}
]
```

| Field | Required | Description |
|---|---|---|
| `email` | yes | Recipient address. Validated for syntax, MX records and disposable-domain block-list (toggleable below). |
| `name` | no | Display name. Empty string allowed. |
| `status` | no | One of `active`, `pending`, `unsubscribed`. Defaults to `active`. |
| `fields` | no | Map of [custom field](#custom-fields) values. Validated per-row; a row whose fields fail validation is rejected (with the validation message as its `reason`) rather than aborting the whole import. |
| `tags` | no | Array of tags to attach to the row. |

### Query parameters

Both default to `true`. Pass `?...=false` to relax validation — useful when you're importing from a source you already trust:

| Parameter | Default | Effect when `false` |
|---|---|---|
| `validate_mx` | `true` | Skip the DNS lookup. Every domain passes this check. Saves ~50 ms per unique domain. |
| `validate_disposable` | `true` | Skip the built-in disposable-domain block-list. Mailinator / 10minutemail / etc. get imported. |

Syntax validation is always on — addresses without a valid `local@domain.tld` form are rejected regardless.

### Response

```json
{
  "imported": 2,
  "duplicates": 0,
  "syntax_invalid": 1,
  "no_mx": 0,
  "disposable": 0,
  "suppressed": 0,
  "rejected": [
    {"email": "BAD", "name": "Junk", "reason": "syntax_invalid"}
  ]
}
```

| Field | Meaning |
|---|---|
| `imported` | New subscribers actually inserted. |
| `duplicates` | Rows whose `email` was already on the project (silent skip — not an error). |
| `syntax_invalid` | Rows that failed RFC 5322 parsing. |
| `no_mx` | Rows whose domain resolves to nothing — no MX record and no A/AAAA fallback (only counted when `validate_mx=true`). |
| `disposable` | Rows whose domain is on the disposable block-list (only counted when `validate_disposable=true`). |
| `suppressed` | Rows whose email is on the project's [suppression list](./suppressions); skipped without insert. |
| `rejected` | Per-row breakdown of every row that didn't make it: `{email, name, reason}`. `reason` is one of `syntax_invalid`, `no_mx`, `disposable`, `suppressed`, `duplicate`, or a custom-field validation message (`field validation failed: ...`). |

Every row that was not imported appears in `rejected`; when no rows fail custom-field validation, the five reject counters plus `imported` sum to the input count. Each imported row dispatches a `subscriber.created` webhook event.

## Bulk Action

```
POST /api/v1/projects/{id}/subscribers/bulk
```

Apply the same operation to many existing subscribers — the dashboard uses this for "select all → delete" or "select all → unsubscribe" flows.

**Request body**

```json
{
  "action": "update_status",
  "status": "unsubscribed",
  "subscriber_ids": ["550e8400-e29b-41d4-a716-446655440000", "550e8400-e29b-41d4-a716-446655440001"]
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `action` | string | yes | One of `delete`, `update_status`, `add_tags`, `remove_tags`, `add_newsletter`, `remove_newsletter`. |
| `subscriber_ids` | string[] | yes | Non-empty list of subscriber UUIDs. |
| `status` | string | required for `update_status` | One of `active`, `pending`, `unsubscribed`. When set to `unsubscribed`, each updated subscriber is added to the project [suppression list](./suppressions) (`reason = unsubscribe`) and dispatches `subscriber.unsubscribed`. |
| `tags` | string[] | required for `add_tags` / `remove_tags` | Non-empty list of tags to add to or remove from every selected subscriber. |
| `newsletter_id` | string | required for `add_newsletter` / `remove_newsletter` | The [newsletter](/api/newsletters) to add every selected subscriber to (clearing any opt-out) or remove them from. |

Requires cookie auth (`subscribers.write` capability) or an API key with the `subscribers:write` scope. For ingesting fresh rows, use [Bulk Import](#bulk-import) — this endpoint operates on already-stored subscriber ids.

**Response** `200 OK` with `{"message":"success"}`. Subscriber ids that don't belong to the project are silently skipped.

## Update Subscriber

```
PATCH /api/v1/projects/{id}/subscribers/{subscriberId}
```

Updates a subscriber's `name`, `status`, and/or [custom field](#custom-fields) values — send any combination of the three:

```json
{
  "name": "Jane Doe",
  "status": "active",
  "fields": {"plan_tier": "team"}
}
```

Valid `status` values: `active`, `pending`, `unsubscribed`. When set to `unsubscribed`, the `unsubscribed_at` timestamp is recorded, the address is added to the project [suppression list](./suppressions) (`reason = unsubscribe`), and `subscriber.unsubscribed` is dispatched.

`name` is trimmed server-side. `fields` **replaces** the subscriber's stored custom field values and is validated against the project's field definitions (unknown keys return `400`). Sending an empty body (none of `name`, `status`, `fields`) returns `400`.

## Custom Fields

Custom fields are typed, project-scoped attributes stored on each subscriber beyond `email`/`name`/`status` (e.g. `plan_tier`, `country`, `birthday`).

Custom fields work in **two steps** — this is the part that trips people up:

1. **Define the field once, at the project level** (`POST /projects/{id}/fields`). This is what "applies to every subscriber" — it declares a typed column available across the whole project. There is no per-subscriber field creation.
2. **Set the value per subscriber** through the `fields` map on the [Add Subscriber](#add-subscriber), [Bulk Import](#bulk-import) or [Update Subscriber](#update-subscriber) endpoints. There is **no** separate "add value" endpoint — values ride along with the subscriber write.

A value for a key that has no definition is rejected with `400` (no schema drift). So always create the definition first, then write values.

Once defined, values are validated on write against the definition, and are available in templates as <span v-pre>`{{custom.KEY}}`</span> and in [segment](/api/segments) rules as `custom.KEY`.

### List field definitions

```
GET /api/v1/projects/{id}/fields
```

```json
[
  {
    "id": "uuid",
    "project_id": "uuid",
    "key": "plan_tier",
    "label": "Plan tier",
    "field_type": "enum",
    "options": ["free", "pro", "team"],
    "required": false,
    "created_at": "2026-01-01T00:00:00Z"
  }
]
```

### Create a field definition

```
POST /api/v1/projects/{id}/fields
```

```json
{
  "key": "plan_tier",
  "label": "Plan tier",
  "field_type": "enum",
  "options": ["free", "pro", "team"],
  "required": false
}
```

| Field | Required | Description |
|---|---|---|
| `key` | yes | Machine key. Must start with a letter and contain only letters, numbers or underscores. Unique per project. Immutable after creation. |
| `label` | no | Human label for the UI. Defaults to `key`. |
| `field_type` | yes | One of `string`, `number`, `date`, `boolean`, `enum`. |
| `options` | required for `enum` | Allowed values for `enum` fields. |
| `required` | no | When `true`, subscriber writes must supply a non-empty value for this key. Defaults to `false`. |

Returns `400` for an invalid key/type or an `enum` with no options, `409` if the key already exists.

Value validation by type: `string` → string, `number` → JSON number, `boolean` → JSON boolean, `date` → `YYYY-MM-DD` string, `enum` → one of `options`.

### Update a field definition

```
PATCH /api/v1/projects/{id}/fields/{fieldId}
```

```json
{"label": "Subscription tier", "options": ["free", "pro", "team", "enterprise"], "required": true}
```

`key` and `field_type` cannot change. Send the full `options` list for `enum` fields.

### Delete a field definition

```
DELETE /api/v1/projects/{id}/fields/{fieldId}
```

Returns `204`. Existing subscriber values for that key stay stored until the subscriber's next write.

## Tags

Tags are free-form labels on a subscriber. Attach them at create/import time (`tags`), in bulk via the [Bulk Action](#bulk-action) endpoint (`add_tags` / `remove_tags`), or set the full list on a single subscriber.

### Set a subscriber's tags

```
PUT /api/v1/projects/{id}/subscribers/{subscriberId}/tags
```

```json
{"tags": ["vip", "beta"]}
```

Replaces the subscriber's entire tag list (deduplicated and trimmed). Returns the updated subscriber.

### List all tags in a project

```
GET /api/v1/projects/{id}/tags
```

Returns the distinct set of tags used across the project's subscribers, sorted:

```json
["beta", "customer", "vip"]
```

## Delete Subscriber

```
DELETE /api/v1/projects/{id}/subscribers/{subscriberId}
```

Returns `204 No Content`.

## Waitlist (Public)

```
POST /api/v1/projects/{id}/waitlist
```

Public endpoint — no authentication required. Designed for landing page waitlist forms.

```json
{
  "email": "user@example.com",
  "template_id": "uuid"
}
```

- Creates a subscriber with `pending` status
- `template_id` must reference an `email`-type template (page templates are reserved for unsubscribe pages); the subscriber's address is available to it as `{{email}}`
- If `template_id` is provided, sends that template as a confirmation email
- `template_id` is optional — omit it to just collect the email without sending a confirmation. The email is informational: it does **not** activate the subscriber.
- Returns `400` if the email or project ID is invalid, `404` if the project does not exist, and `409` if the email is already on the waitlist
- Subject to the global per-IP rate limit (default 600 requests/min per IP, configurable via `RATE_LIMIT_PER_MINUTE`)
- Email format is validated

**Response**

```json
{"message": "joined"}
```

**Quick test from the terminal:**

```bash
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/waitlist" \
  -H "Content-Type: application/json" \
  -d '{"email":"user@example.com","template_id":"YOUR_TEMPLATE_ID"}'
```

**From a landing page in the browser:**

```javascript
const res = await fetch('https://your-instance.com/api/v1/projects/{id}/waitlist', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
        email: userEmail,
        template_id: 'uuid-of-confirmation-template'
    }),
});
```

No API key needed. The endpoint sets `Access-Control-Allow-Origin: *` so it's safe to call from frontend JavaScript on any domain.
