#!/bin/sh
set -e

MIGRATE_URL="${MIGRATIONS_DATABASE_URL:-$DATABASE_URL}"

echo "[senddock] Running migrations..."
attempt=1
until goose -dir ./migrations postgres "$MIGRATE_URL" up; do
    if [ "$attempt" -ge 5 ]; then
        echo "[senddock] Migrations failed after $attempt attempts, giving up"
        exit 1
    fi
    echo "[senddock] Migration attempt $attempt failed (another replica may be migrating), retrying in 3s..."
    attempt=$((attempt + 1))
    sleep 3
done

if [ -n "$MIGRATIONS_DATABASE_URL" ] && command -v senddock-cli >/dev/null 2>&1; then
    senddock-cli migrate ensure-role
fi

unset MIGRATIONS_DATABASE_URL MIGRATE_URL

echo "[senddock] Starting server..."
exec ./senddock
