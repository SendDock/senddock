# Environment Variables

All configuration is done via environment variables. For self-hosting deployments see the [installation guide](/self-hosting/installation) — `install.sh` autogenerates `.env` for you, and Option 2 (manual compose) ships a copy-paste reference. If you're running the backend from source, copy `.env.example` to `.env` in the `backend/` directory.

## Required

| Variable | Description |
|----------|-------------|
| `DATABASE_URL` | PostgreSQL connection string used by the SendDock runtime process (DML only when `MIGRATIONS_DATABASE_URL` is set). |
| `JWT_SECRET` | Secret used for JWT session signing **and** the HMAC on click-tracking/unsubscribe URLs. Use a random string, min 32 chars (`openssl rand -hex 32`). Rotating it invalidates active sessions immediately; set `JWT_SECRET_PREVIOUS` to keep recently issued unsubscribe and click-tracking links working during a grace window. |

## Optional

| Variable | Description | Default |
|----------|-------------|---------|
| `PORT` | HTTP port the binary listens on inside the container. Not the same as `SENDDOCK_PORT`, which the compose file uses to map the host port. Leave at `8080` unless you know why you're changing it. | `8080` |
| `MIGRATIONS_DATABASE_URL` | Optional PostgreSQL connection string used only by `entrypoint.sh` when running `goose` migrations (DDL), then unset before starting the runtime server. When unset, migrations fall back to `DATABASE_URL`. See [Database roles](/self-hosting/configuration#database-roles). | _falls back to `DATABASE_URL`_ |
| `REDIS_URL` | Redis connection string. Rate limiting is backed by Redis, so **always configure it in production / any internet-facing deployment**. Only omit it in ephemeral local/test environments. | — |
| `FRONTEND_URL` | Browser origin the dashboard is served from in a **split-frontend** setup, used for CORS headers. When set it takes precedence for CORS over the [Public URL](/guide/instance-settings#public-url); when unset, CORS falls back to the Public URL, then to `http://localhost:5173`. On the single-binary self-hosted image the dashboard is already served from the Public URL origin, so leave this unset unless you host the SPA separately. When it starts with `https://`, auth cookies are issued with `Secure: true`. | _empty (CORS falls back to Public URL, then `http://localhost:5173`)_ |
| `PUBLIC_URL` | Cloud mode (`CLOUD=true`) only. On self-hosted deployments, set the public URL from the dashboard under **Instance** instead (the environment fallback was removed in v0.9). | _stored in the database_ |
| `CLOUD` | Switches the binary to cloud mode. Truthy values `true` / `1` / `yes` (case-insensitive) select cloud; anything else — including unset — stays self-hosted. The legacy `DEPLOYMENT_MODE` variable was removed in v0.9. | _unset_ |
| `SENDDOCK_LICENSE_KEY` | Cloud mode (`CLOUD=true`) only. On self-hosted deployments, activate your Pro / Team license from the dashboard under **Instance → License** ([Instance settings](/guide/instance-settings#pro-license)); the self-hosted environment fallback was removed in v0.9. | — |
| `RATE_LIMIT_PER_MINUTE` | Per-IP request cap for the **global** rate limiter (fixed 60s window, applied to every HTTP endpoint except `/health`, `/metrics`, `/.well-known/security.txt`, and `/security.txt`). Independent from the hard-coded per-project sending limits on `/send`, `/send/batch`, `/broadcast` (those are not configurable). Lower this on small deployments behind a single egress IP; raise it for high-traffic apps. Only enforced when `REDIS_URL` is set. | `600` |
| `SENDDOCK_WATCHTOWER_URL` | URL of the [Watchtower](https://github.com/nicholas-fedor/watchtower) HTTP API (typically `http://watchtower:8080` on the Docker network). When set and reachable, the dashboard's update modal shows an "Update now" button that triggers a Watchtower scan + image refresh. When unset, the modal falls back to the manual `docker compose pull && up -d` command. See [Updating → One-click updates](/self-hosting/updating#one-click-updates-from-the-dashboard-watchtower). | — |
| `SENDDOCK_WATCHTOWER_TOKEN` | Bearer token expected by Watchtower's HTTP API (set as `WATCHTOWER_HTTP_API_TOKEN` on the Watchtower container). Required when `SENDDOCK_WATCHTOWER_URL` is set. | — |
| `TEMPLATE_LIBRARY_URL` | Manifest URL for the starter library shown by the **★ Browse library** modal on the Templates page. Override to point at a private fork or a curated internal gallery — the schema is documented in the [public repo](https://github.com/SendDock/senddock-templates). The backend caches the manifest in Redis for one hour, so changes take up to an hour to propagate. Setting it explicitly to an empty value (`""`, `off`, `disabled`, or `false`) disables the library and hides the button; leaving it unset uses the default public manifest. | `https://raw.githubusercontent.com/SendDock/senddock-templates/main/index.json` |
| `ENCRYPTION_KEY` | Dedicated secret (min 32 chars) used to encrypt SMTP passwords, IMAP bounce passwords, and the stored Pro license key at rest. Separating it from `JWT_SECRET` lets you rotate session signing keys without breaking stored credentials. If unset, falls back to `JWT_SECRET` and logs a startup warning. See [Rotating Secrets](/self-hosting/rotating-secrets). | _falls back to `JWT_SECRET`_ |
| `ENCRYPTION_KEYS` | Comma-separated list of encryption keys (**newest first**, min 32 chars each) for zero-downtime key rotation. Takes precedence over `ENCRYPTION_KEY`. New writes always use the first key; reads decrypt with any key in the list and lazily re-encrypt with the newest key. SendDock refuses to boot if configured keys cannot decrypt existing stored data. | — |
| `JWT_SECRET_PREVIOUS` | Optional previous `JWT_SECRET` accepted during a short grace window when verifying unsubscribe and click-tracking link signatures after rotating `JWT_SECRET`. Sessions are still invalidated immediately. | — |
| `WEBHOOK_ALLOWED_PORTS` | Comma-separated list of TCP ports allowed for outbound webhook URLs. Requests targeting any other port are rejected unless **Allow private network destinations** is enabled on a self-hosted instance. | `80,443` |
| `SYSTEM_SMTP_HOST` | Optional SMTP relay hostname used for system emails such as password reset links. Uses strict TLS certificate verification whenever TLS (port 465 or STARTTLS) is negotiated. When unset on self-hosted instances, the **Forgot password?** page directs admins to `senddock-cli admin reset-password`. | — |
| `SYSTEM_SMTP_PORT` | SMTP port for `SYSTEM_SMTP_HOST`. | `587` |
| `SYSTEM_SMTP_USER` | Optional SMTP authentication username for `SYSTEM_SMTP_HOST` (omit both `USER` and `PASSWORD` for unauthenticated internal relays). | — |
| `SYSTEM_SMTP_PASSWORD` | Optional SMTP authentication password for `SYSTEM_SMTP_HOST`. | — |
| `SYSTEM_SMTP_FROM` | Sender address (`From`) for system emails (required alongside `SYSTEM_SMTP_HOST`). | — |

## Compose-only (not read by the binary)

These are consumed by the bundled `docker-compose.image.yml` / `docker-compose.prod.yml` to wire the stack together. The Go binary never reads them.

| Variable | Description | Default |
|----------|-------------|---------|
| `POSTGRES_PASSWORD` | Password for the bundled Postgres owner/migration role (`senddock`). Required — both production composes refuse to start while it is unset or empty, which is why `.env.production.example` ships it empty. Generate with `openssl rand -hex 24` (hex avoids `/` characters in Postgres connection URIs). | — |
| `POSTGRES_APP_PASSWORD` | Optional separate password for the DML-only runtime Postgres role (`senddock_app`) created by the bundled Compose init script. Defaults to `POSTGRES_PASSWORD`. | `$POSTGRES_PASSWORD` |
| `POSTGRES_APP_USER` | Username for the runtime Postgres role in the bundled Compose files. Existing pre-v0.9 volumes that were initialized without the split-role script can set `POSTGRES_APP_USER=senddock` to keep using the single role until migrating. | `senddock_app` |
| `SENDDOCK_PORT` | Host port the SendDock container is exposed on. Mapped to `8080` inside the container (which is what `PORT` controls). Set to e.g. `9090` to reach SendDock at `http://host:9090`. | `8080` |

## Advanced overrides

You almost never need these — they're escape hatches for non-default deployments.

| Variable | Description | Default |
|----------|-------------|---------|
| `SENDDOCK_LICENSE_ENDPOINT` | Override the Lemon Squeezy API root the license validator calls — for a self-hosted Lemon Squeezy instance or a proxy in front of the licensing API. Only read by binaries built with the `licensedev` build tag, so it has **no effect on official images** or on any other build. Test mode uses the same URL but a different key, so you do **not** need to set this for test mode. | `https://api.lemonsqueezy.com/v1` |
| `FRONTEND_DIST_PATH` | Filesystem path to the built frontend SPA (`index.html` and assets). The official Docker image sets this to `/app/frontend/dist`. Override only if you serve the SPA from a custom location. | `../frontend/dist` |
| `DISPOSABLE_DOMAINS_FILE` | Path to a newline-separated list of disposable email domains used by the import validator. Built-in list ships with the binary; domains in the file are **added** to it (it does not replace the built-in list). | _built-in_ |

::: tip Where is the public URL now?
Outgoing emails contain links like the unsubscribe URL and the open-tracking pixel. SendDock cannot guess what URL recipients will see — it has to be told.

Since v0.8 this lives in the database, not in the environment. You set it on the Setup screen the first time you open SendDock, and change it any time under **Instance** in the dashboard. Changes apply immediately, with no restart. Support for reading `PUBLIC_URL` from the environment on self-hosted instances was removed in v0.9.

On the hosted product the environment stays in charge, because there is no Instance screen for a tenant to reach. Changing `PUBLIC_URL` there applies on the next boot.
:::

## Deployment Modes

### self-hosted (default)

- Public sign-up endpoints are not mounted; the only path to the first user is the **Setup** screen on first boot.
- Single-user by default. Adding more users requires the **Team** license, which unlocks the admin "Create user" flow on workspaces (see [Workspaces](./workspaces)).

### cloud

- Public sign-up endpoints are mounted — used by the senddock.dev managed product, not by self-host installs.
- Multi-user accounts with plan-based limits.

## Example .env

```bash
DATABASE_URL=postgres://senddock:senddock_dev@localhost:5434/senddock?sslmode=disable
JWT_SECRET=change-this-to-a-32-char-or-longer-random-secret
PORT=8080
REDIS_URL=redis://localhost:6380
FRONTEND_URL=https://email.mycompany.com
```
