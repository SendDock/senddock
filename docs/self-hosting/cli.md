# Admin & Operations CLI (`senddock-cli`)

`senddock-cli` is a server-side admin and operations binary bundled in the official SendDock Docker image at `/usr/local/bin/senddock-cli`. It connects directly to PostgreSQL (and Redis for health checks) using the same environment variables as the server — no HTTP round-trips and no browser login required.

Run it inside your container with:

```bash
docker compose exec senddock senddock-cli --help
```

*(If you built from source with `docker-compose.prod.yml`, replace `senddock` with the service name `app`: `docker compose -f docker-compose.prod.yml exec app senddock-cli --help`.)*

## Global conventions

- **Help**: pass `--help` on the root command or any subcommand (`senddock-cli admin --help`, `senddock-cli secrets --help`, etc.).
- **JSON output**: add `--json` to any command (except `migrate`) for machine-parseable output in CI/automation scripts.
- **Secrets via stdin**: omitting `--password` or `--key` reads the value from stdin so secrets do not end up in shell history.
- **Exit codes**: `0` success, `1` invalid arguments or user error, `2` system or database error.

## Environment variables

| Variable | Used by |
|---|---|
| `DATABASE_URL` | All database commands (`admin`, `secrets`, `license`, `health`, and `migrate` fallback) |
| `MIGRATIONS_DATABASE_URL` | `migrate` (preferred DDL connection string; falls back to `DATABASE_URL`) |
| `REDIS_URL` | `health` (optional — reports `not_configured` when unset) |
| `ENCRYPTION_KEYS` / `ENCRYPTION_KEY` / `JWT_SECRET` | `secrets rotate` and `license` |

## Commands

### `admin create`

Create an admin account and its initial workspace non-interactively (useful for Ansible, Terraform, or CI bootstrap):

```bash
senddock-cli admin create --email admin@example.com --name "Admin"
```

Flags:
- `--email <email>` (required)
- `--name <name>` (optional; defaults to the local part of the email)
- `--password <password>` (optional; min 8 chars; reads from stdin if omitted)
- `--json`

### `admin reset-password`

Reset an existing user's password and immediately revoke all of their active refresh tokens:

```bash
echo "NewStrongPass1!" | docker compose exec -T senddock senddock-cli admin reset-password --email admin@example.com --yes
```

Flags:
- `--email <email>` (required)
- `--password <password>` (optional; min 8 chars; reads from stdin if omitted)
- `--yes` (skip interactive confirmation prompt)
- `--json`

### `admin list`

List all workspace owners and admins:

```bash
docker compose exec senddock senddock-cli admin list
docker compose exec senddock senddock-cli admin list --json
```

### `secrets rotate`

Eagerly re-encrypt all stored SMTP passwords, IMAP bounce passwords, and Pro license keys encrypted with an older key or legacy format using the newest (first) key in `ENCRYPTION_KEYS`. See [Rotating Secrets](/self-hosting/rotating-secrets).

```bash
# Preview how many rows need rotation without writing
docker compose exec senddock senddock-cli secrets rotate --dry-run

# Perform eager rotation
docker compose exec senddock senddock-cli secrets rotate
```

Flags:
- `--dry-run` (report counts without updating the database)
- `--json`

### `license activate` / `license status`

Store an encrypted Pro/Team license key in `instance_settings`, or inspect whether the stored key is readable with the active keyring. Because `license activate` writes directly to PostgreSQL without hitting the HTTP server, restart the SendDock container afterward for the running process to pick up the new key (or activate from **Instance → License** in the dashboard to apply live without restarting):

```bash
echo "YOUR_LICENSE_KEY" | docker compose exec -T senddock senddock-cli license activate
docker compose exec senddock senddock-cli license status
```

Flags:
- `license activate`: `--key <key>` (reads from stdin if omitted), `--json`
- `license status`: `--json`

### `migrate up | down | status | ensure-role`

Run `goose` database migrations directly from the CLI using `MIGRATIONS_DATABASE_URL` (falling back to `DATABASE_URL`), or idempotently provision the DML-only runtime role (`senddock_app`) and table/sequence grants with `migrate ensure-role`:

```bash
docker compose run --rm --entrypoint senddock-cli senddock migrate status
docker compose run --rm --entrypoint senddock-cli senddock migrate up
docker compose run --rm --entrypoint senddock-cli senddock migrate ensure-role
```

Use `docker compose run --rm --entrypoint senddock-cli` on split-role deployments because the running server container unsets `MIGRATIONS_DATABASE_URL` at startup. On single-role setups where `DATABASE_URL` owns the schema, `docker compose exec senddock senddock-cli migrate status` works as well.

Flags:
- `--dir <path>` (optional; auto-detects `./migrations`, `/app/migrations`, or `./backend/migrations`)

### `health`

Verify PostgreSQL and Redis connectivity:

```bash
docker compose exec senddock senddock-cli health
docker compose exec senddock senddock-cli health --json
```

Returns exit code `0` when healthy and `2` if PostgreSQL or Redis fails.

### `version`

Print the binary version:

```bash
docker compose exec senddock senddock-cli version
docker compose exec senddock senddock-cli version --json
```
