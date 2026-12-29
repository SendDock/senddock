# Bounces

A **bounce** is when an email cannot be delivered. SendDock detects bounces three different ways and feeds all of them into the same project [suppression list](./suppressions), so a recipient that hard-bounces once stops receiving sends — without you having to do anything.

![Email logs filtered to bounced messages](/screenshots/bounces.png)

Bounced messages show up in the [email logs](./sending#email-logs) with a `bounced` status — filter the Logs view to **Bounced** to see them all.

## What gets classified as a bounce

| Bounce type | What happens |
|---|---|
| **Hard** (5xx — mailbox doesn't exist, domain doesn't exist, address rejected) | Recipient is added to the suppression list, log row is marked `bounced`, `email.bounced` webhook fires. |
| **Soft** (4xx — temporary deferral, mailbox full, greylisting) | Log row marked `failed`, **not** added to the suppression list. Retry on your side if you want. |

SendDock only suppresses on hard (`5xx`) bounces. Soft bounces are surfaced in the email log so you can decide what to do with them.

## How SendDock detects bounces

There are three sources, all enabled per project. Each one writes to the suppression list; only in-session 5xx bounces fire the `email.bounced` webhook (IMAP and webhook ingestion update the log and suppression list silently).

### 1. In-session SMTP (5xx during MAIL FROM, RCPT TO or DATA)

This one is on by default and needs zero configuration. When SendDock talks to your SMTP server and the destination MTA rejects a message with a 5xx code during `MAIL FROM`, `RCPT TO` or `DATA`, SendDock catches the response in the same connection, classifies it, and:

- marks the email log row as `bounced`,
- adds the recipient to the project suppression list with reason `bounce`,
- fires an `email.bounced` webhook (if configured).

This catches the cleanest case: addresses that don't exist on a major provider (Gmail, Outlook, your customer's company server) and respond synchronously.

### 2. Public webhook endpoint

For providers that do **out-of-band** bounce reporting (Mailgun, Postmark, SES via SNS, etc.), each project gets a public ingest URL:

```
POST https://<your-host>/webhooks/bounces/{project_id}?token=<bounce_token>
```

The endpoint accepts:

- **Generic JSON** — a single object `{"email": "user@example.com", "reason": "..."}` or a JSON array of objects; when `reason` is omitted the `type` field is used instead.
- **Mailgun event payloads** — sent verbatim from a Mailgun **Permanent failure** webhook with `event-data.event` set to `"failed"` or `"rejected"`.

Configure the destination in your provider's UI to point to that URL. The bounce token is shown in the project's **Settings** page (**Bounce ingestion webhook** section) and can be rotated from the same screen.

### 3. IMAP poller

For SMTP providers without webhooks (your own VPS, an old shared host), SendDock can scan a bounce mailbox over IMAP every 5 minutes.

In the project's **Settings** page, the **Bounce mailbox (IMAP)** section lets you configure:

- IMAP host + port (TLS only)
- Mailbox username + password
- Folder to scan (defaults to `INBOX`)

The poller logs in over TLS, scans for unread messages, and for each one:

1. Looks for an **RFC 3464 DSN** — a Delivery Status Notification, the machine-readable bounce report mail servers send back to the sender — which carries the failed address in a `Final-Recipient:` header (e.g. `Final-Recipient: rfc822;user@example.com`).
2. Falls back to scanning the body for a `5xx` line and extracting the address there.
3. When a bounce recipient is found, adds it to the suppression list and marks that IMAP message `\Seen` so it's not processed again. Unread messages that don't match a bounce are left unread.

The poller never deletes messages — it only flags matched bounce messages as read.

::: info Destination validation
Like SMTP and webhooks, the IMAP bounce host is resolved and validated at save time and pinned at dial time. Loopback, private network, link-local, and cloud metadata addresses are blocked by default. On self-hosted instances that poll an internal IMAP server, enable **Allow private network destinations** under [Instance settings](/guide/instance-settings#outbound-destinations).
:::

## Where bounces show up

| Where | What you see |
|---|---|
| **Email logs** | The send row's status is marked `bounced` (immediately for in-session 5xx, or updated from `sent` to `bounced` for webhook/IMAP reports). |
| **Suppression list** | Bounced recipients appear with reason `bounce`. |
| **Project stats** | `bounced` and `suppressed` are tracked separately from `sent` and `failed` in the stats endpoint. The dashboard's Overview cards cover Total Emails, Sent and Failed. |
| **Webhooks** | `email.bounced` fires once on in-session SMTP 5xx hard bounces with `{ "log_id", "project_id", "to_email", "subject", "smtp_code", "reason" }` in `data`. |
| **Audit log (Pro)** | Bounce-mailbox config changes and bounce-token rotations are recorded. |

## Webhook payload

```json
{
  "id": "evt_b7c9e2f4-1a3d-4e6b-8c02-5f7a9d1e3b40",
  "type": "email.bounced",
  "created_at": "2026-04-30T14:22:11Z",
  "data": {
    "log_id": "4e6b8c02-5f7a-49d1-9e3b-40b7c9e2f4a3",
    "project_id": "9d1f4a6c-2b8e-4c31-a5d7-6e8f0b2c4a15",
    "to_email": "user@example.com",
    "subject": "Welcome",
    "smtp_code": 550,
    "reason": "5.1.1 mailbox unavailable"
  }
}
```

Signed with `X-SendDock-Signature: t=<unix>,v1=<hex>` over `<t>.<raw_body>`, using the webhook's secret. See [Webhooks → Verifying the signature](./webhooks#verifying-the-signature).

## Why this matters

Hard-bouncing the same address twice is how senders get flagged by Gmail/Outlook reputation systems. SendDock's three detection sources plus the suppression list mean once an address bounces, it never gets sent to again from that project — so your sender reputation stays clean without manual list hygiene.

## Resending after a bounce

If you've fixed the underlying issue (typo in the address, recipient was on vacation responder, etc.), remove the entry from **Suppressions** in the UI or via `DELETE /api/v1/projects/{id}/suppressions/{suppressionId}`. The next send to that recipient will go through.

## See also

- [Suppression list](./suppressions) — how skipped recipients are tracked and managed.
- [Webhooks](./webhooks) — full event reference and signature verification.
- [Sending](./sending) — how `/send`, `/send/batch` and `/broadcast` interact with bounces and suppressions.
