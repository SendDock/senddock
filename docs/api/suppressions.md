# Suppressions API

Manage the per-project suppression list — addresses that `/send`, `/send/batch` and `/broadcast` will skip. See the [Suppressions guide](../guide/suppressions) for the conceptual model and how the list interacts with bounces and unsubscribes.

Accepts both cookie auth (`suppressions.write` capability for mutations) and scoped API keys (`suppressions:read` for listing, `suppressions:write` for adding or removing entries).

The cURL examples below use `-b cookies.txt` (or replace with `-H "Authorization: Bearer sk_..."` using a scoped key).

## List suppressions

```
GET /api/v1/projects/{id}/suppressions
```

### Query parameters

| Parameter | Type | Description |
|---|---|---|
| `limit` | int (default `50`, max `200`) | Page size. |
| `offset` | int (default `0`) | Pagination offset. |
| `reason` | string | Filter to a single reason (`bounce`, `complaint`, `manual`, `unsubscribe`). Optional. |

### Response

```json
{
  "suppressions": [
    {
      "id": "550e8400-e29b-41d4-a716-446655440000",
      "project_id": "660e8400-e29b-41d4-a716-446655440001",
      "email": "user@example.com",
      "reason": "bounce",
      "source": "webhook ingest: 550 5.1.1 mailbox unavailable",
      "created_at": "2026-04-30T14:22:11Z",
      "last_seen_at": "2026-05-02T09:00:03Z"
    }
  ],
  "total": 1284
}
```

`source` is optional free-text recorded at insert time (e.g. the SMTP error code that caused the bounce). `last_seen_at` is only refreshed when the same address is added to the list again — a send that skips a suppressed address never touches it.

### Example

```bash
curl -G "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/suppressions" \
  -b cookies.txt \
  --data-urlencode "reason=bounce" \
  --data-urlencode "limit=100"
```

## Add suppressions

```
POST /api/v1/projects/{id}/suppressions
```

Add one or more addresses to the list. Already-suppressed entries are silently de-duplicated.

### Request body

```json
{
  "emails": ["user@example.com", "OTHER@example.com"],
  "reason": "manual",
  "source": "imported from legacy ESP"
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `emails` | string[] | yes | One or more addresses. Whitespace trimmed, lower-cased server-side. |
| `reason` | string | no | One of `bounce`, `complaint`, `manual`, `unsubscribe`. Defaults to `manual`. (`bounce`, `complaint` and `unsubscribe` are written automatically by the system; `manual` is for hand-created entries.) |
| `source` | string | no | Free-text note (≤ 255 chars), shown in the UI's `source` column and in audit log entries. |

### Response

```json
{ "added": 2, "skipped": 0 }
```

`skipped` counts rows rejected as invalid (empty after trim or missing `@`) or that failed to write; already-suppressed addresses are upserted (refreshing `last_seen_at`) and counted in `added`.

### Capability

Requires the `suppressions.write` capability (`owner` and `admin` roles; `developer` and `viewer` get `403`) or a scoped API key holding `suppressions:write`.

### Example

```bash
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/suppressions" \
  -b cookies.txt \
  -H "Content-Type: application/json" \
  -d '{"emails":["user@example.com"],"reason":"manual","source":"imported from legacy ESP"}'
```

## Remove a suppression

```
DELETE /api/v1/projects/{id}/suppressions/{suppressionId}
```

Removes the entry. The next send to that address will go through normally — useful when you've confirmed a bounce was a typo or the recipient asked back in. Note: an entry created automatically on unsubscribe (reason `unsubscribe`) sits alongside the subscriber's `unsubscribed` status — removing only the suppression re-enables transactional sends; set the subscriber's status back to `active` (PATCH `/subscribers/{id}`) for broadcasts to reach them again.

### Response

`204 No Content` on success.

### Capability

Requires `suppressions.write`.

### Example

```bash
curl -X DELETE "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/suppressions/550e8400-e29b-41d4-a716-446655440000" \
  -b cookies.txt
```

## Errors

| Status | Cause |
|---|---|
| `400` | `emails` array is empty / missing, or invalid `suppressionId` UUID. |
| `401` | Missing or invalid session cookie or API key. |
| `403` | The role lacks `suppressions.write`, the API key belongs to another project, or the API key lacks `suppressions:read` / `suppressions:write`. |
| `404` | Project not found (including a malformed project UUID under cookie auth). `DELETE` is idempotent and returns `204` if `suppressionId` does not exist. |

## Audit

`POST` and `DELETE` are recorded in the [Pro audit log](./audit-log) with the `suppression.add` and `suppression.delete` actions respectively. The metadata for `add` includes `{ "added": N, "reason": "..." }` (plus `"source"` when supplied).
