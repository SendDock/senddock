# API Keys

API keys allow external applications to authenticate with SendDock's API. Each key is scoped to a single project.

![The API Keys section in project Settings](/screenshots/api-keys.png)

## Creating a Key

Go to **Settings** in the project sidebar, find the **API Keys** section, and click **+ Create Key**. Give it a descriptive name and pick either a preset (**Sending only**, **Newsletter signup**, **Read-only**, **Full access**) or individual scopes.

![Creating an API key with scopes and presets](/screenshots/new-api-key-modal.png)

The key is shown only once after creation. Copy it immediately.

You can adjust a key's scopes later without rotating its secret by clicking **Scopes** on the key row.

## Key Format

Keys use the format `sk_` followed by 64 hex characters:

```
sk_a1b2c3d4e5f6...
```

The `sk_` prefix identifies it as a SendDock API key. Only the first 10 characters (prefix) are stored and shown in the UI. The full key is hashed with SHA-256 before storage.

## Using a Key

Pass the key in the `Authorization` header:

```bash
curl -X POST https://your-instance.com/api/v1/projects/{id}/send \
  -H "Authorization: Bearer sk_your_full_key_here" \
  -H "Content-Type: application/json" \
  -d '{"to":"user@example.com","template_id":"YOUR_TEMPLATE_ID","data":{"name":"Jane"}}'
```

## Key Scopes

Every API key carries an explicit list of scopes. Requests missing the required scope receive `403 Forbidden`:

| Preset | Scopes granted | Typical use |
|---|---|---|
| **Sending only** | `send` | Transactional emails from backend services |
| **Newsletter signup** | `subscribers:write` | Public signup forms and webhooks adding subscribers |
| **Read-only** | `stats:read`, `subscribers:read`, `templates:read`, `segments:read`, `webhooks:read`, `campaigns:read`, `suppressions:read` | Dashboards, BI syncs, monitoring |
| **Full access** | All 15 scopes (`send`, `broadcast`, `stats:read`, and `:read` / `:write` across subscribers, templates, segments, webhooks, campaigns, suppressions) | Full project automation and CI/CD |

A key is always strictly bound to its own project. It never grants access to other projects, SMTP/IMAP credentials, API key management, workspace-level operations, or account/instance settings — those remain cookie-auth only.

## Last Used

SendDock tracks when each key was last used. Check this in Settings to identify unused keys.

## Revoking a Key

Click **Revoke** next to the key in Settings. This is immediate and permanent. Any application using that key will stop working.

## API

See [API Keys API](/api/api-keys) for the REST API reference.
