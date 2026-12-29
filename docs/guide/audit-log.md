# Audit log <Badge type="warning" text="Pro" />

The audit log records every sensitive action taken on a project (and, on Team plans, on the workspace itself — workspace and member changes are recorded with a `workspace` target) — who did it, when, against what, and from which IP. Available on Pro and Team. Entries are written on every plan: the license gates **reading** the log, not recording it. Without a Pro license, the UI tab remains visible and shows a Pro upgrade prompt while the endpoint answers `402 Payment Required`, and actions are still recorded in the database.

![The audit log with filterable actions](/screenshots/audit-log.png)

## What gets recorded

| Category | Actions |
|---|---|
| Project lifecycle | `project.create`, `project.update`, `project.delete` |
| Unsubscribe page | `project.unsubscribe_template_updated` |
| Instance settings (DB-only) | `instance.settings.updated`, `instance.private_destinations.toggled` *(stored with `project_id = NULL`, `workspace_id = NULL` in `audit_log`; not scoped to a single project or workspace view)* |
| SMTP & deliverability config | `smtp.update`, `bounce_imap.update`, `bounce_token.rotate` |
| API keys | `api_key.create`, `api_key.scopes_updated`, `api_key.revoke` |
| Webhooks | `webhook.create`, `webhook.delete` |
| Suppressions | `suppression.add`, `suppression.delete` |
| Subscribers | `subscriber.newsletters_updated`, `subscriber.bulk_delete`, `subscriber.bulk_update_status`, `subscriber.bulk_add_tags`, `subscriber.bulk_remove_tags`, `subscriber.bulk_add_newsletter`, `subscriber.bulk_remove_newsletter` |
| Custom fields | `field.created`, `field.updated`, `field.deleted` |
| Segments | `segment.created`, `segment.updated`, `segment.deleted` |
| Newsletters | `newsletter.created`, `newsletter.updated`, `newsletter.deleted` |
| Workspace (Team) | `workspace.create`, `workspace.rename`, `workspace.delete`, `workspace.member_added`, `workspace.member_removed`, `workspace.member_role_changed`, `workspace.user_created` |
| Sends | `broadcast.send` |

Each entry stores:

- **`created_at`** — UTC, ISO 8601.
- **`user_id`** — UUID of the user who took the action. Resolve to email via [`GET /workspaces/{id}/members`](../api/workspaces#list-members) when displaying.
- **`action`** — the string from the table above.
- **`target_type`** + **`target_id`** — the entity affected (`project`, `api_key`, `webhook`, `suppression`, `workspace`, `field`, `subscriber`, `newsletter`, `segment`, `template`, `instance`).
- **`metadata`** — action-specific JSON (e.g. for `smtp.update` you get `smtp_host`, `smtp_user`, `from_email` — never the password).
- **`ip_address`** + **`user_agent`** — request context, IP parsed from `X-Forwarded-For` if present.

## Where to see it

There are two trails, because there are two scopes:

- **A project's** — open **Audit Log** in the project sidebar. Everything done inside that project: its settings, its keys, its webhooks, its sends.
- **A workspace's** — open **Workspace audit log** in the workspace menu. Who created, renamed or deleted the workspace, and who was added, promoted or removed. These entries belong to the workspace and not to any one of its projects, so they are listed once here rather than repeated in every project's log — and they are readable even when the workspace has no projects yet.

Filter by action or by date range in either one. Action metadata is shown inline in the **Details** column (`key=value · key=value`).

## API

```bash
# Cookie auth only — log in first and pass the saved cookie jar.
curl -b cookies.txt \
  "https://your-instance.com/api/v1/projects/{project_id}/audit-log?limit=50&action=smtp.update"
```

Query parameters:

- `limit` — max rows (default 50, max 200).
- `offset` — pagination offset (default 0).
- `action` — filter by exact action string.
- `from`, `to` — RFC 3339 timestamps to bound the window.

Response:

```json
{
  "entries": [
    {
      "id": "b7c9e2f4-1a3d-4e6b-8c02-5f7a9d1e3b40",
      "user_id": "9d1f4a6c-2b8e-4c31-a5d7-6e8f0b2c4a15",
      "action": "smtp.update",
      "target_type": "project",
      "target_id": "4e6b8c02-5f7a-49d1-9e3b-40b7c9e2f4a3",
      "metadata": {
        "smtp_host": "smtp.mailgun.org",
        "smtp_user": "postmaster@acme.com",
        "from_email": "hello@acme.com"
      },
      "ip_address": "203.0.113.42",
      "user_agent": "Mozilla/5.0 ...",
      "created_at": "2026-04-30T14:22:11Z"
    }
  ],
  "total": 1842
}
```

The endpoint is cookie-only — API keys can't read the audit log because the actor identity is mandatory and a project-scoped key has none. Resolve `user_id` to a display name / email via [`GET /workspaces/{id}/members`](../api/workspaces#list-members) when rendering the list.

## What it doesn't record

The audit log is for **administrative** actions, not data-plane traffic. It does **not** record:

- Individual `/send` calls (those are in the email log — millions of rows).
- Open or click events (those are in the analytics tables).
- Read operations (`GET /subscribers`, etc.).
- Login attempts — the auth layer keeps only a short-lived Redis failure counter (10 failures per identifier in a 15-minute window) to lock out brute force. There is no login history stored anywhere and nothing to query.

If you need a full request log, use your reverse proxy's access log — Nginx, Caddy and Traefik all log per-request and are the right tool for that. The audit log is the curated subset of events worth showing in a "Who changed our SMTP password?" investigation.

## Retention

Entries are kept indefinitely by default. There's no built-in pruning — it's a small append-only table and on a typical install 12 months of changes is on the order of a few thousand rows. If you want a rolling window you can run a `DELETE FROM audit_log WHERE created_at < now() - interval '180 days'` from `psql`.

## See also

- [Webhooks](./webhooks) — webhook create/delete is in the audit log.
- [Suppressions](./suppressions) — suppression add/remove is in the audit log.
- [Workspaces](./workspaces) — workspace and member changes (Team) are in the audit log.
