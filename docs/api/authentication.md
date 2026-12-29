# Authentication

SendDock has two auth schemes for two audiences:

- **API key (`Authorization: Bearer sk_...`)** — the primary way to integrate. Project-scoped. Use for backend code, transactional sends, CI scripts.
- **Cookie session (HttpOnly JWT)** — used by the bundled dashboard SPA. Documented here in case you build your own UI on top of the same API.

Two more public endpoints have their own credentials (no Bearer header, no cookie):

- **Webhook delivery signatures** — outbound HTTP POSTs to your URL carry `X-SendDock-Signature: t=...,v1=...`. Verify with HMAC-SHA256. See [Webhooks guide → Verifying the signature](../guide/webhooks#verifying-the-signature).
- **Bounce webhook ingest** — `POST /webhooks/bounces/{projectId}?token=...` uses a per-project URL token. See [Bounces API → Public ingest endpoint](./bounces#public-ingest-endpoint).

## API key auth (recommended)

Pass the key in the `Authorization` header:

```
Authorization: Bearer sk_your_api_key
```

Keys are project-scoped — the URL `{id}` segment must match the key's project (a mismatch returns `403`). Create, update scopes, and revoke keys in **Project → Settings → API Keys** or via the [API Keys API](./api-keys).

### Scopes and endpoints that accept API keys

Every API key carries an explicit set of scopes evaluated through the same capability layer as user roles:

| Scope | Unlocks |
|---|---|
| `send` | `POST /send` |
| `broadcast` | `POST /send/batch`, `POST /broadcast` |
| `stats:read` | `GET /stats` |
| `subscribers:read` | `GET /subscribers`, `GET /tags`, `GET /fields`, `GET /newsletters`, `GET /subscribers/{subscriberId}/newsletters` |
| `subscribers:write` | `POST /subscribers`, `POST /subscribers/bulk`, `PATCH/DELETE /subscribers/{subscriberId}`, `POST /subscribers/import`, `PUT /subscribers/{subscriberId}/tags`, `POST/PATCH/DELETE /newsletters`, `PUT /subscribers/{subscriberId}/newsletters` |
| `templates:read` | `GET /templates`, `GET /templates/{templateId}`, `GET /templates/library` |
| `templates:write` | `POST /templates`, `PUT/DELETE /templates/{templateId}`, `POST /templates/library/{libraryId}/use` |
| `segments:read` | `GET /segments`, `POST /segments/preview` |
| `segments:write` | `POST /segments`, `PATCH/DELETE /segments/{segmentId}`, `POST /segments/preview` |
| `webhooks:read` | `GET /webhooks`, `GET /webhooks/{webhookId}`, `GET /webhooks/{webhookId}/deliveries` |
| `webhooks:write` | `POST /webhooks`, `PATCH/DELETE /webhooks/{webhookId}` |
| `campaigns:read` | `GET /campaigns` |
| `campaigns:write` | `POST /campaigns`, `PATCH/DELETE /campaigns/{campaignId}` |
| `suppressions:read` | `GET /suppressions` |
| `suppressions:write` | `POST /suppressions`, `DELETE /suppressions/{suppressionId}` |

Dashboard presets when creating a key:
- **Sending only** (default): `send`
- **Newsletter signup**: `subscribers:write`
- **Read-only**: `stats:read`, `subscribers:read`, `templates:read`, `segments:read`, `webhooks:read`, `campaigns:read`, `suppressions:read`
- **Full access**: all 15 scopes

Keys created before v0.9 (or created via API without a `scopes` array) default to `["send", "broadcast", "subscribers:write", "stats:read"]`. Project settings, SMTP/IMAP config, workspace/member management, and API key management remain cookie-only.

### Errors

| Status | Body | Meaning |
|---|---|---|
| `401` | `{"error":"missing or invalid api key"}` | `Authorization` header missing or does not start with `Bearer sk_`. |
| `401` | `{"error":"invalid api key"}` | Key does not match an active key in the database (unknown or revoked). |
| `403` | `{"error":"api key does not match project"}` | Key belongs to a different project than the `{id}` in the URL. |
| `403` | `{"error":"this key lacks the <scope> scope"}` | Valid key, but missing the required scope for this endpoint. |
| `401` | `{"error":"missing access token"}` | Calling a cookie-only endpoint (such as project settings or API key management) without a session cookie — API keys are not accepted there. |
| `403` | `{"error":"your role does not allow this action"}` | Cookie auth, and your role lacks the capability for this endpoint. |

## Cookie session (dashboard SPA)

The bundled web dashboard uses HttpOnly JWT cookies. If you're building your own frontend against the same backend, you can use the same flow.

### Login

```
POST /api/v1/auth/login
```

```json
{
  "email": "user@example.com",
  "password": "yourpassword"
}
```

Sets an `access_token` (15 min lifetime) and `refresh_token` (2 hours) cookie, both `HttpOnly` and `SameSite=Lax`. `Secure` is set when the deployment's origin is `https`.

### Refresh

```
POST /api/v1/auth/refresh
```

No body. The browser sends `refresh_token` automatically. Returns rotated cookies. The dashboard SPA calls this transparently when a 401 fires from an expired access token.

### Logout

```
POST /api/v1/auth/logout
```

Invalidates the refresh token server-side and clears both cookies.

### Get current user

```
GET /api/v1/me
```

```json
{
  "user_id": "550e8400-e29b-41d4-a716-446655440000",
  "email": "you@example.com",
  "name": "Your Name",
  "plan": "pro",
  "created_at": "2026-01-01T00:00:00Z",
  "totp_enabled": false
}
```

`plan` returns the user's Cloud plan (`"free"`, `"starter"`, `"growth"`, or `"scale"`) and stays `"free"` on self-hosted installs. To read the active self-hosted Pro/Team license tier (`"free"`, `"pro"`, or `"team"`), query `GET /api/v1/license/status`.

### Change password

```
POST /api/v1/me/password
```

```json
{
  "current_password": "...",
  "new_password": "..."
}
```

Verifies `current_password` with bcrypt, then validates `new_password` against the registration rules: min 8 chars, at least one uppercase, one digit, one special character. Returns `200` on success, `400` on weak new password, `401` on bad current password.

Changing the password revokes every outstanding refresh token, so all other sessions are logged out and their refresh attempts fail. The current access token keeps working until it expires (up to 15 minutes).

### Password reset

Check whether email password recovery is enabled on this instance:

```
GET /api/v1/auth/password-reset/status
```

Returns `{"enabled": true}` when a system mailer (`SYSTEM_SMTP_HOST` + `SYSTEM_SMTP_FROM`, or the hosted Cloud mailer) is configured.

Request a single-use 30-minute reset link (rate-limited to 5 requests per email per 15 minutes → `429`; returns `503` if email password reset is not configured on the instance; otherwise always returns `200` regardless of whether the email exists):

```
POST /api/v1/auth/forgot-password
```

```json
{
  "email": "you@example.com"
}
```

Response (`200`):

```json
{
  "message": "If an account exists for that email, a password reset link has been sent."
}
```

Complete the reset with the token from the email link (validates password rules, revokes all existing refresh tokens; returns `200` with `{"message":"password updated"}`, or `400` on invalid/expired token or weak password):

```
POST /api/v1/auth/reset-password
```

```json
{
  "token": "...",
  "new_password": "..."
}
```

## Two-factor authentication

TOTP with single-use recovery codes. See the dashboard-side flow in [Your account & security → 2FA](../guide/account#two-factor-authentication).

### Begin setup

```
POST /api/v1/me/2fa/setup
```

No body. Response:

```json
{
  "otpauth_url": "otpauth://totp/SendDock:you@example.com?secret=...&issuer=SendDock",
  "secret": "BASE32SECRET",
  "recovery_codes": ["...", "...", "..."]
}
```

Recovery codes are shown once here and on [Regenerate recovery codes](#regenerate-recovery-codes) — the dashboard only keeps them in the modal while it is open (never persisted client-side), so store them safely or regenerate a fresh set later.

### Confirm setup

```
POST /api/v1/me/2fa/verify
```

```json
{ "code": "123456" }
```

Validates the 6-digit TOTP code against the secret from `/setup`. On success, 2FA is **enabled** on the account; subsequent logins require the second step. Returns `400` on wrong code.

### Disable 2FA

```
POST /api/v1/me/2fa/disable
```

```json
{ "password": "...", "code": "123456" }
```

`code` is either a valid TOTP code or a single-use recovery code. Both fields are required — no password, no code, no disable, and there is no admin override.

### Regenerate recovery codes

```
POST /api/v1/me/2fa/recovery-codes
```

```json
{ "code": "123456" }
```

Requires a valid TOTP code. Invalidates the existing set and returns ten fresh ones:

```json
{ "recovery_codes": ["...", "...", "..."] }
```

### Login second step

When `/api/v1/auth/login` succeeds against an account with 2FA enabled, it returns `200` with `requires_2fa: true` and a two-factor token instead of setting session cookies:

```json
{ "requires_2fa": true, "two_factor_token": "..." }
```

Complete the login by posting to:

```
POST /api/v1/auth/2fa
```

```json
{ "two_factor_token": "...", "code": "123456" }
```

`code` is a TOTP code or a recovery code. On success, session cookies are set the same way as a regular login. The two-factor token is short-lived (5 minutes) and only valid for this exchange.

## Email-verified signup (Cloud)

On the managed cloud, accounts are created through a public signup endpoint and must verify their email before they can log in.

### Sign up

```
POST /api/v1/auth/signup
```

```json
{ "email": "user@example.com", "password": "yourpassword", "name": "Your Name" }
```

Creates the account as **inactive** and emails a verification link. Returns `201` with `{"message":"Check your email to activate your account."}`. The account cannot log in until the link is used. Rate-limited per IP and per email.

### Verify email

```
POST /api/v1/auth/verify
```

```json
{ "token": "..." }
```

The token comes from the emailed link (`/auth/verify?token=...`), valid for 24 h and single-use. On success the email is marked verified and, for signup, the session is started — login cookies are set in the same response.

### Resend verification

```
POST /api/v1/auth/resend-verification
```

```json
{ "email": "user@example.com" }
```

Re-sends the link to an unverified account. Returns `200` whether or not the account exists/needs activation, so you can't probe which emails are registered.

> Self-hosted instances use the setup screen + admin **Create user** instead — there is no public signup endpoint in that mode.

## Device confirmation (Cloud, login)

Logging in from a **new device** with no 2FA sends an email confirmation instead of a normal login.

### Login (new device)

When `POST /api/v1/auth/login` succeeds but the device isn't trusted, it returns:

```json
{ "requires_device_confirmation": true }
```

and emails a confirmation link. Trusted devices (a `device_id` cookie already verified) skip this and log in normally.

The link (`/auth/verify?token=...`) only **approves** the pending login — it never starts a session on the device that opens it. The device that started the login polls and completes:

```
GET /api/v1/auth/pending-login/status
```

Reads the `pending_login` cookie and returns `{ "approved": true }` once the link has been opened (and `{ "approved": false }` until then, or if the attempt is missing or expired).

```
POST /api/v1/auth/pending-login/complete
```

Completes the login **on the device that started it** — login cookies are set here, and the `pending_login` cookie is cleared. This is what lets you open the emailed link on your phone and still sign in on your computer.

## First-boot setup

These two endpoints exist only until the first user is created — after that `POST /api/v1/setup` fails while `GET /api/v1/setup/status` keeps answering. Self-hosted instances run them via the **Setup** screen the first time you open the dashboard; you almost never need to call them by hand.

### Status

```
GET /api/v1/setup/status
```

```json
{
  "setup_required": true,
  "deployment_mode": "self-hosted",
  "public_url": "",
  "session_idle_timeout_minutes": 120,
  "template_library_enabled": true
}
```

`setup_required` flips to `false` once at least one user exists.

### Complete setup

```
POST /api/v1/setup
```

```json
{
  "name": "Admin",
  "email": "admin@example.com",
  "password": "yourpassword",
  "public_url": "https://mail.example.com"
}
```

`public_url` is optional; when provided, it is saved to instance settings immediately. Returns `201 Created` with `{"message":"setup complete"}` and sets login cookies in the same response. Calling this when users already exist returns `403 Forbidden` with `{"error":"setup already completed"}`.

## Instance settings (self-hosted)

Mounted only when `CLOUD` is unset/false. Cookie auth only; requires the caller to be a workspace `owner`.

### Get instance settings

```
GET /api/v1/instance/settings
```

```json
{
  "public_url": "https://mail.example.com",
  "session_idle_timeout_minutes": 120,
  "allow_private_destinations": false
}
```

### Update instance settings

```
PATCH /api/v1/instance/settings
```

All fields are optional; omitted fields keep their current values:

```json
{
  "public_url": "https://mail.example.com",
  "session_idle_timeout_minutes": 60,
  "allow_private_destinations": false
}
```

`session_idle_timeout_minutes` must be between `5` and `1440`. Changes apply immediately without restarting and write an `instance.settings.updated` audit entry (plus `instance.private_destinations.toggled` when `allow_private_destinations` changes).
