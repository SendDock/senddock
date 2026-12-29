# Python SDK

The official Python SDK wraps SendDock's project-scoped REST API in a typed client (`py.typed`) — zero required runtime dependencies (stdlib `urllib.request`), `Retry-After`-aware retries, webhook signature verification, and an optional `httpx` async client.

```bash
pip install git+https://github.com/SendDock/senddock-python.git
```

For `AsyncSendDock`:

```bash
pip install "senddock[async] @ git+https://github.com/SendDock/senddock-python.git"
```

Source lives at [SendDock/senddock-python](https://github.com/SendDock/senddock-python). Python 3.9+, MIT licensed.

::: tip Server-side only
Keep API keys in your backend (API routes, workers, crons), never in client-side code. Create keys with only the scopes each service needs (`send`, `broadcast`, `subscribers:write`, `stats:read`, etc.).
:::

## Setup

```python
import os
from senddock import SendDock

senddock = SendDock(
    base_url="https://mail.yourcompany.com",
    project_id="your-project-uuid",
    api_key=os.environ["SENDDOCK_API_KEY"],
)
```

Create the key under **Project → Settings → API Keys**. Keys are project-scoped, so the client always talks to the project the key belongs to. Optional knobs: `max_retries` (default `2`, set `0` to disable) and `timeout` (default `30.0` seconds).

## Async client

Install the `async` extra (`pip install "senddock[async] @ git+https://github.com/SendDock/senddock-python.git"`) and use `AsyncSendDock` as an async context manager:

```python
import os
from senddock import AsyncSendDock

async with AsyncSendDock(
    base_url="https://mail.yourcompany.com",
    project_id="your-project-uuid",
    api_key=os.environ["SENDDOCK_API_KEY"],
) as senddock:
    await senddock.send({"to": "ada@example.com", "template_id": "tpl-id"})
```

## Sending

Requires the `send` scope. `send()` accepts the three shapes the [send endpoint](./sending) supports:

```python
senddock.send({"to": "ada@example.com", "template_id": "tpl-id", "data": {"name": "Ada"}})

senddock.send({"subscriber_id": "sub-id", "template_id": "tpl-id"})

senddock.send({"to": "ada@example.com", "subject": "Hi", "html_body": "<h1>Hello</h1>"})
```

A suppressed recipient does not raise — the API answers `200` with `{"message": "suppressed", "suppressed": 1}` (or `{"sent": 0, "failed": 0, "suppressed": 1}` for the `subscriber_id` shape) and the SDK passes that through.

### Batch

Requires the `broadcast` scope. Up to 500 recipients per call, each with their own variables:

```python
result = senddock.send_batch({
    "template_id": "tpl-id",
    "recipients": [
        {"to": "ada@example.com", "data": {"name": "Ada"}},
        {"to": "alan@example.com", "data": {"name": "Alan"}},
    ],
})
# {"sent": 2, "failed": 0, "suppressed": 0}
```

### Broadcast

Requires the `broadcast` scope. Target all active subscribers, a saved [segment](./segments), or a [newsletter](./newsletters):

```python
senddock.broadcast({"template_id": "tpl-id"})
senddock.broadcast({"template_id": "tpl-id", "segment_id": "seg-id"})
senddock.broadcast({"template_id": "tpl-id", "newsletter_id": "nl-id"})
```

Broadcasts require the instance to have a [public URL](/guide/instance-settings#public-url) configured so recipients receive a working unsubscribe link. `segment_id` and `newsletter_id` are mutually exclusive.

## Importing subscribers

Requires the `subscribers:write` scope. Import one row or tens of thousands with optional MX and disposable-domain validation:

```python
report = senddock.import_subscribers(
    [{"email": "ada@example.com", "name": "Ada", "tags": ["beta"], "fields": {"plan": "pro"}}],
    {"validate_mx": True, "validate_disposable": True},
)
# {"imported": 1, "duplicates": 0, "syntax_invalid": 0, "no_mx": 0, "disposable": 0, "suppressed": 0, "rejected": []}
```

## Stats

Requires the `stats:read` scope:

```python
stats = senddock.stats()
# {"total": 1520, "sent": 1480, "failed": 12, "bounced": 8, "suppressed": 20, "opened": 980}
```

## Verifying webhooks

SendDock signs outbound [webhooks](./webhooks) with `X-SendDock-Signature: t=<unix>,v1=<hmac>`. Always verify against the **raw** request bytes before parsing JSON:

```python
import json
import os
from fastapi import FastAPI, HTTPException, Request
from senddock import verify_webhook_signature

app = FastAPI()

@app.post("/webhooks/senddock")
async def handle_senddock_webhook(request: Request) -> dict[str, bool]:
    raw_body = await request.body()
    valid = verify_webhook_signature(
        payload=raw_body,
        signature=request.headers.get("X-SendDock-Signature", ""),
        secret=os.environ["SENDDOCK_WEBHOOK_SECRET"],
    )
    if not valid:
        raise HTTPException(status_code=401, detail="Invalid signature")
    event = json.loads(raw_body)
    return {"ok": True}
```

The check uses constant-time comparison (`hmac.compare_digest`) and rejects timestamps older than 5 minutes by default.

## Error handling & retries

Every non-2xx response and transport failure raises `SendDockError`:

```python
from senddock import SendDockError

try:
    senddock.send({"to": "ada@example.com", "template_id": "tpl-id"})
except SendDockError as err:
    err.status          # 401, 403, 404, 429... or 0 for network/timeout errors
    err.code            # "unauthorized", "not_found", "rate_limited", ...
    err.message         # the API's error string
    err.is_rate_limit   # convenience flags: is_auth_error, is_not_found, is_rate_limit, is_network_error
```

The client automatically retries `429` (honoring `Retry-After`, capped at 60s), `500`/`502`/`503`/`504`, and transient network errors with exponential backoff.

## What the SDK covers

The SDK wraps the core runtime endpoints: sending, batch sends, broadcasts, subscriber imports, stats, and webhook signature verification. Additional scoped API endpoints (templates, segments, newsletters, webhooks, campaigns, suppressions) can be called directly over REST using a scoped API key — see [Authentication → Scopes](./authentication#scopes-and-endpoints-that-accept-api-keys).

Found a gap or a bug? Open an issue on [senddock-python](https://github.com/SendDock/senddock-python/issues).
