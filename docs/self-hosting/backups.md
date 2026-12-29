# Backups & Recovery

SendDock keeps everything that matters in one Postgres database — subscribers, templates, projects, campaigns, logs, API keys, the audit log, encrypted SMTP credentials, and (on self-hosted) your public URL, session timeout and activated license key. A regular, tested backup is the only thing standing between you and a corrupted volume, a fat-fingered `down -v`, or a host disk failure.

::: warning Why this matters more than it looks
Migrations are **forward-only** and run automatically on container start. They're additive today — destructive DDL lives only in goose `Down` blocks, which an update never runs — so the everyday risk isn't data loss, it's **no rollback path**: once a migration runs forward, the previous image can't read the new schema. If a maintenance window goes sideways, restoring a dump you took **before** the update is your way back. Take one every time.
:::

## What to back up

| What | Where it lives | Need it? |
|---|---|---|
| Postgres data | `pgdata` volume | **Yes** — subscribers, templates, projects, logs, campaigns, API keys, audit log, encrypted SMTP credentials. |
| `.env` | Repo root on the host | **Yes** — `JWT_SECRET` signs click-tracking, unsubscribe and session tokens; `ENCRYPTION_KEY` / `ENCRYPTION_KEYS` encrypt SMTP/IMAP credentials and Pro license keys at rest; `POSTGRES_PASSWORD` (and `POSTGRES_APP_PASSWORD`) authenticate Postgres. Losing `ENCRYPTION_KEY` prevents SendDock from decrypting stored credentials on startup; losing `JWT_SECRET` invalidates every active session and signed link. |
| `docker-compose.yml` | Repo root on the host | Helpful — captures any tag pin, port override or Watchtower wiring you've added. |
| Redis data | `redisdata` volume | No — only caches and counters; rebuilds from the database on next boot. |

## Take a snapshot

Plain SQL — portable and human-readable (`--clean --if-exists` makes restoring into an already-migrated database safe):

```bash
docker compose exec -T postgres pg_dump -U senddock --clean --if-exists senddock \
    > senddock-backup-$(date +%F).sql
```

Custom format — smaller, and `pg_restore` can parallelise it:

```bash
docker compose exec -T postgres pg_dump -U senddock -Fc senddock \
    > senddock-backup-$(date +%F).dump
```

Whichever format you pick, copy `.env` off-host the same day — the dump is useless for a full recovery without the secrets that signed the data:

```bash
cp .env env-backup-$(date +%F).env
```

## Schedule it

A minimal host cron job: nightly custom-format dump, keep 7 days locally.

```bash
0 3 * * * cd /opt/senddock && docker compose exec -T postgres pg_dump -U senddock -Fc senddock > /var/backups/senddock/$(date +\%F).dump && find /var/backups/senddock -mtime +7 -delete
```

Recommended cadence:

- **Daily** Postgres dump, retained 7 days locally + 30 days off-site.
- **Weekly** full backup that also captures `.env` and `docker-compose.yml`.
- **Before every upgrade** — a one-off dump labeled with the source and target version (`senddock-pre-0.9.0.dump`). This is the lowest-friction rollback path if a migration goes sideways.

### Off-site & encryption

Local backups protect against application-level corruption — they don't protect against the host going away. Sync the daily dump to object storage with server-side encryption (S3 SSE-S3 / SSE-KMS, Backblaze B2 at-rest, GCS CMEK), or use `restic` / `rclone crypt` for client-side encryption to any remote. If regulation or sensitivity demands it, encrypt before upload: `gpg -c senddock-backup-$(date +%F).dump` or `age -p` against a passphrase you store with a different provider.

## Restore into a clean instance

This is the full recovery path — a brand-new host, or the same host after a `down -v`. Restore into an **empty** database so nothing collides.

1. Bring up Postgres and Redis with the **same `JWT_SECRET`, `ENCRYPTION_KEY` / `ENCRYPTION_KEYS`, and `POSTGRES_PASSWORD`** as the backup (restore your `.env` first), and stop the SendDock app container while restoring so active workers do not contend for table locks:

   ```bash
   docker compose up -d postgres redis
   docker compose stop senddock
   ```

2. Restore the dump.

   Plain SQL (works into an empty database, or into an already-migrated database if dumped with `--clean --if-exists`):

   ```bash
   cat senddock-backup-YYYY-MM-DD.sql | \
       docker compose exec -T postgres psql -U senddock senddock
   ```

   Custom format — parallel, and `--clean --if-exists` drops existing objects first so a re-run is idempotent:

   ```bash
   docker compose cp senddock-backup-YYYY-MM-DD.dump postgres:/tmp/in.dump
   docker compose exec postgres pg_restore -U senddock -d senddock --clean --if-exists -j 4 /tmp/in.dump
   ```

3. Start SendDock so migrations/role grants verify and in-memory state (schedulers, caches) seeds from the restored data:

   ```bash
   docker compose up -d senddock
   ```

The restored database keeps every project, subscriber, template, suppression entry and log row. Because SMTP/IMAP credentials and license keys are encrypted at rest with `ENCRYPTION_KEY` / `ENCRYPTION_KEYS` (or `JWT_SECRET` on legacy installs), keep `.env` backed up alongside every dump — when `ENCRYPTION_KEY` / `ENCRYPTION_KEYS` is configured, SendDock checks decryption of a sample encrypted row per table on startup and refuses to boot if the key doesn't match (on legacy `JWT_SECRET`-fallback installs, mismatched keys fail later when decrypting credentials).

## Rehearse the restore

The only thing worse than no backup is a backup you've never restored. Once a month, spin up a throwaway Postgres container, `pg_restore` the latest dump into it, and confirm the row counts match production:

```bash
docker run --rm -d --name senddock-restore-test -e POSTGRES_PASSWORD=test -e POSTGRES_USER=senddock -e POSTGRES_DB=senddock postgres:17
docker cp senddock-backup-YYYY-MM-DD.dump senddock-restore-test:/tmp/in.dump
docker exec senddock-restore-test pg_restore -U senddock -d senddock --no-owner --no-acl -j 4 /tmp/in.dump
docker exec senddock-restore-test psql -U senddock -d senddock -c "SELECT count(*) FROM subscribers;"
docker rm -f senddock-restore-test
```

Five minutes that turn an untested artifact into a tested recovery path.

## Before you update

Updates preserve your data — the `pgdata` volume is never touched by an image swap — but the safe habit is unchanged:

1. **Pin your image tag** so you control update timing (see [Updating](./updating#updating-a-prebuilt-image-install)).
2. **Take a labeled dump first** (`senddock-pre-<version>.dump`).
3. Update. If a migration misbehaves and rolling back the tag isn't enough because the schema already moved forward, restore that pre-update dump into a clean instance using the steps above.

See [Updating → Rolling back](./updating#rolling-back) for tag and single-migration rollbacks that don't need a full restore.
