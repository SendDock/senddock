# Rotating Secrets

SendDock separates **signing** (`JWT_SECRET`, used for sessions and signed email links) from **encryption at rest** (`ENCRYPTION_KEY` / `ENCRYPTION_KEYS`, used for stored SMTP passwords, IMAP bounce passwords, and Pro license keys).

If `ENCRYPTION_KEY` and `ENCRYPTION_KEYS` are unset, SendDock falls back to `JWT_SECRET` and logs a startup warning so existing installations upgrade without downtime.

## Splitting `ENCRYPTION_KEY` from `JWT_SECRET` (first time)

If your instance previously ran with only `JWT_SECRET`, migrate stored credentials to a dedicated encryption key without interrupting email delivery:

1. Generate a new 32+ character key:
   ```bash
   openssl rand -hex 32
   ```
2. Set `ENCRYPTION_KEYS` with the **new key first** and your current `JWT_SECRET` second:
   ```bash
   ENCRYPTION_KEYS=<new_key>,<current_jwt_secret>
   ```
3. Restart SendDock.
   - On startup, SendDock verifies it can decrypt a sample stored license key, SMTP password, and IMAP password, refusing to boot if a key is wrong or missing.
   - Stored license keys are re-encrypted immediately on boot.
   - Run `senddock-cli secrets rotate` to eagerly re-encrypt every project's SMTP and IMAP passwords (including idle/paused projects):
     ```bash
     docker compose exec senddock senddock-cli secrets rotate
     docker compose exec senddock senddock-cli secrets rotate --dry-run
     ```
4. Once `senddock-cli secrets rotate --dry-run` reports `"rotated": 0` (zero rows remaining on `<current_jwt_secret>`), drop `<current_jwt_secret>` and switch to:
   ```bash
   ENCRYPTION_KEY=<new_key>
   ```

## Rotating `ENCRYPTION_KEYS`

To rotate an existing `ENCRYPTION_KEY`:

1. Generate a new key: `openssl rand -hex 32`.
2. Set `ENCRYPTION_KEYS=<new_key>,<old_key>` (newest first). You may also prefix entries with explicit IDs (`k2:<new_key>,k1:<old_key>`); otherwise SendDock derives a stable key fingerprint automatically.
3. Restart SendDock. All new writes and lazy re-encryptions use `<new_key>` in versioned format (`v1:<key_id>:<ciphertext>`), while `<old_key>` stays readable.
4. To re-encrypt every remaining row immediately instead of waiting for lazy re-encryption, run [`senddock-cli secrets rotate`](/self-hosting/cli#secrets-rotate):
   ```bash
   # Preview how many rows still use an older key
   docker compose exec senddock senddock-cli secrets rotate --dry-run

   # Re-encrypt all stored credentials and license keys with the newest key
   docker compose exec senddock senddock-cli secrets rotate
   ```
5. Once `senddock-cli secrets rotate --dry-run` reports zero remaining rows on `<old_key>`, remove `<old_key>` from `ENCRYPTION_KEYS` (or switch back to `ENCRYPTION_KEY=<new_key>`) and restart. SendDock also verifies a sample encrypted row per table on startup (`LIMIT 1` per column) and refuses to boot if that sample cannot be decrypted — always rely on `secrets rotate --dry-run` rather than startup alone to confirm every row was rotated.

## Rotating `JWT_SECRET`

::: warning Split `ENCRYPTION_KEY` first if you have not already
If `ENCRYPTION_KEY` and `ENCRYPTION_KEYS` are still unset on your instance, stored SMTP passwords, IMAP passwords, and Pro/Team license keys are encrypted with `JWT_SECRET`. `JWT_SECRET_PREVIOUS` is **only** used to verify unsubscribe and click-tracking links — it is **not** added to the encryption keyring. Complete [Splitting `ENCRYPTION_KEY` from `JWT_SECRET`](#splitting-encryption_key-from-jwt_secret-first-time) first, or rotating `JWT_SECRET` will break stored credentials and license decryption.
:::

Rotating `JWT_SECRET` immediately invalidates all active user sessions (users will be prompted to sign in again).

To keep in-flight **unsubscribe** and **click-tracking** links from recently sent emails working while you rotate:

1. Generate a new `JWT_SECRET`: `openssl rand -hex 32`.
2. Move your old value into `JWT_SECRET_PREVIOUS` and set the new value in `JWT_SECRET`:
   ```bash
   JWT_SECRET=<new_jwt_secret>
   JWT_SECRET_PREVIOUS=<old_jwt_secret>
   ```
3. Restart SendDock. All newly issued sessions and newly sent email links use `<new_jwt_secret>`, while unsubscribe and click links signed with `<old_jwt_secret>` continue to verify during the grace window.
4. After your desired grace period (for example 7–30 days), remove `JWT_SECRET_PREVIOUS` and restart.
