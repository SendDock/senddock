# Code examples

Copy-paste-ready snippets for the most common SendDock operations in **cURL, JavaScript (Node), Python, Java, C# and PHP**.

::: tip Using TypeScript, JavaScript, or Python? Skip the boilerplate
The official [TypeScript SDK](./sdk) (`npm install @senddock/sdk`) and [Python SDK](./sdk-python) (`pip install git+https://github.com/SendDock/senddock-python.git`) wrap the runtime API in typed clients — auth, retries, timeouts, webhook verification, and error handling included.
:::

Every example uses three placeholders — replace them once and the rest works:

| Placeholder | What goes there |
|---|---|
| `YOUR_BASE_URL` | The base URL of your SendDock instance, e.g. `https://senddock.example.com`. |
| `YOUR_API_KEY` | A project-scoped API key (`sk_…`). Create one in **Settings → API Keys**, see the [API Keys API](./api-keys). |
| `YOUR_PROJECT_ID` | The project UUID. It's the segment after `/projects/` in the dashboard URL. |

The API root is always `${YOUR_BASE_URL}/api/v1`. Authentication is `Authorization: Bearer ${YOUR_API_KEY}` with a key carrying the required scope for each endpoint. Cookie-only endpoints are noted on each reference page — full scope matrix at [Authentication → Scopes](./authentication#scopes-and-endpoints-that-accept-api-keys).

All request and response bodies are `application/json` unless stated otherwise.

## Send a single email (template)

Sends a template to one address. Variables in the template like `{{name}}` get replaced from `data`.

::: code-group

```bash [cURL]
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/send" \
  -H "Authorization: Bearer $YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "to": "user@example.com",
    "template_id": "YOUR_TEMPLATE_ID",
    "data": { "name": "Jane" }
  }'
```

```js [JavaScript]
const res = await fetch(
  `${YOUR_BASE_URL}/api/v1/projects/${YOUR_PROJECT_ID}/send`,
  {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${YOUR_API_KEY}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      to: 'user@example.com',
      template_id: 'YOUR_TEMPLATE_ID',
      data: { name: 'Jane' },
    }),
  }
)
if (!res.ok) throw new Error(await res.text())
const result = await res.json()
```

```python [Python]
import requests

res = requests.post(
    f"{YOUR_BASE_URL}/api/v1/projects/{YOUR_PROJECT_ID}/send",
    headers={"Authorization": f"Bearer {YOUR_API_KEY}"},
    json={
        "to": "user@example.com",
        "template_id": "YOUR_TEMPLATE_ID",
        "data": {"name": "Jane"},
    },
    timeout=10,
)
res.raise_for_status()
result = res.json()
```

```java [Java]
// Java 11+, no extra dependencies
import java.net.URI;
import java.net.http.*;
import java.time.Duration;

var body = """
    {"to":"user@example.com","template_id":"YOUR_TEMPLATE_ID","data":{"name":"Jane"}}
    """;

var req = HttpRequest.newBuilder()
    .uri(URI.create(YOUR_BASE_URL + "/api/v1/projects/" + YOUR_PROJECT_ID + "/send"))
    .header("Authorization", "Bearer " + YOUR_API_KEY)
    .header("Content-Type", "application/json")
    .timeout(Duration.ofSeconds(10))
    .POST(HttpRequest.BodyPublishers.ofString(body))
    .build();

var res = HttpClient.newHttpClient().send(req, HttpResponse.BodyHandlers.ofString());
if (res.statusCode() >= 400) throw new RuntimeException(res.body());
```

```csharp [.NET / C#]
// .NET 6+, System.Net.Http + System.Text.Json
using System.Net.Http;
using System.Net.Http.Json;
using System.Net.Http.Headers;

using var http = new HttpClient { BaseAddress = new Uri($"{YOUR_BASE_URL}/api/v1/") };
http.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", YOUR_API_KEY);

var payload = new {
    to = "user@example.com",
    template_id = "YOUR_TEMPLATE_ID",
    data = new { name = "Jane" }
};

var res = await http.PostAsJsonAsync($"projects/{YOUR_PROJECT_ID}/send", payload);
res.EnsureSuccessStatusCode();
var result = await res.Content.ReadFromJsonAsync<Dictionary<string, object>>();
```

```php [PHP]
<?php
$ch = curl_init("$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/send");
curl_setopt_array($ch, [
    CURLOPT_RETURNTRANSFER => true,
    CURLOPT_POST           => true,
    CURLOPT_HTTPHEADER     => [
        "Authorization: Bearer $YOUR_API_KEY",
        "Content-Type: application/json",
    ],
    CURLOPT_POSTFIELDS => json_encode([
        "to"          => "user@example.com",
        "template_id" => "YOUR_TEMPLATE_ID",
        "data"        => ["name" => "Jane"],
    ]),
]);
$body   = curl_exec($ch);
$status = curl_getinfo($ch, CURLINFO_HTTP_CODE);
curl_close($ch);
if ($status >= 400) throw new RuntimeException($body);
$result = json_decode($body, true);
```

:::

A successful call returns `{"message": "sent"}` (or `{"sent": 1, "failed": 0}` for the subscriber variant). Common failure modes:

- `400` — body doesn't match any of the three send shapes documented in [Sending → Send](./sending#send).
- `401` — missing / wrong API key.
- `429` — per-project rate limit hit (60 req/min on `/send`). Honor `Retry-After`.

## Send raw HTML (no template)

For one-off transactional emails without creating a template first.

::: code-group

```bash [cURL]
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/send" \
  -H "Authorization: Bearer $YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "to": "user@example.com",
    "subject": "Password reset",
    "html_body": "<p>Click <a href=\"https://example.com/reset?t=abc\">here</a> to reset.</p>"
  }'
```

```js [JavaScript]
await fetch(`${YOUR_BASE_URL}/api/v1/projects/${YOUR_PROJECT_ID}/send`, {
  method: 'POST',
  headers: {
    Authorization: `Bearer ${YOUR_API_KEY}`,
    'Content-Type': 'application/json',
  },
  body: JSON.stringify({
    to: 'user@example.com',
    subject: 'Password reset',
    html_body: '<p>Click <a href="https://example.com/reset?t=abc">here</a> to reset.</p>',
  }),
})
```

```python [Python]
requests.post(
    f"{YOUR_BASE_URL}/api/v1/projects/{YOUR_PROJECT_ID}/send",
    headers={"Authorization": f"Bearer {YOUR_API_KEY}"},
    json={
        "to": "user@example.com",
        "subject": "Password reset",
        "html_body": '<p>Click <a href="https://example.com/reset?t=abc">here</a> to reset.</p>',
    },
).raise_for_status()
```

```java [Java]
var body = """
    {"to":"user@example.com","subject":"Password reset","html_body":"<p>Click <a href=\\"https://example.com/reset?t=abc\\">here</a>.</p>"}
    """;
// Same HttpClient setup as the previous example.
```

```csharp [.NET / C#]
await http.PostAsJsonAsync($"projects/{YOUR_PROJECT_ID}/send", new {
    to        = "user@example.com",
    subject   = "Password reset",
    html_body = "<p>Click <a href=\"https://example.com/reset?t=abc\">here</a> to reset.</p>",
});
```

```php [PHP]
curl_setopt($ch, CURLOPT_POSTFIELDS, json_encode([
    "to"        => "user@example.com",
    "subject"   => "Password reset",
    "html_body" => '<p>Click <a href="https://example.com/reset?t=abc">here</a> to reset.</p>',
]));
```

:::

`subject`, `html_body` and `to` are all required when no `template_id` is provided. The response is `{"message": "sent"}`.

## Batch send

Send the same template to many recipients with per-recipient variables (requires the `broadcast` scope on the API key). Hard cap of **500 recipients per call** — the API rejects larger batches with a `400`. At 10 calls per minute per project that adds up to 5,000 recipients per minute; for full lists use [Broadcast](#broadcast-to-all-subscribers).

::: code-group

```bash [cURL]
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/send/batch" \
  -H "Authorization: Bearer $YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "template_id": "YOUR_TEMPLATE_ID",
    "recipients": [
      {"to": "a@example.com", "data": {"name": "Alice"}},
      {"to": "b@example.com", "data": {"name": "Bob"}}
    ]
  }'
```

```js [JavaScript]
const recipients = users.map(u => ({ to: u.email, data: { name: u.name } }))

await fetch(`${YOUR_BASE_URL}/api/v1/projects/${YOUR_PROJECT_ID}/send/batch`, {
  method: 'POST',
  headers: {
    Authorization: `Bearer ${YOUR_API_KEY}`,
    'Content-Type': 'application/json',
  },
  body: JSON.stringify({ template_id: 'YOUR_TEMPLATE_ID', recipients }),
})
```

```python [Python]
recipients = [{"to": u.email, "data": {"name": u.name}} for u in users]

requests.post(
    f"{YOUR_BASE_URL}/api/v1/projects/{YOUR_PROJECT_ID}/send/batch",
    headers={"Authorization": f"Bearer {YOUR_API_KEY}"},
    json={"template_id": "YOUR_TEMPLATE_ID", "recipients": recipients},
).raise_for_status()
```

```java [Java]
// Build the JSON with your library of choice (Jackson, Gson, ...).
// Conceptually:
//   {"template_id":"...","recipients":[{"to":"...","data":{...}}, ...]}
// Then POST to /projects/{id}/send/batch with the same headers as before.
```

```csharp [.NET / C#]
var recipients = users.Select(u => new {
    to   = u.Email,
    data = new { name = u.Name }
}).ToArray();

await http.PostAsJsonAsync(
    $"projects/{YOUR_PROJECT_ID}/send/batch",
    new { template_id = "YOUR_TEMPLATE_ID", recipients }
);
```

```php [PHP]
$recipients = array_map(fn($u) => [
    "to"   => $u["email"],
    "data" => ["name" => $u["name"]],
], $users);

curl_setopt($ch, CURLOPT_URL, "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/send/batch");
curl_setopt($ch, CURLOPT_POSTFIELDS, json_encode([
    "template_id" => "YOUR_TEMPLATE_ID",
    "recipients"  => $recipients,
]));
```

:::

The response is `{"sent": N, "failed": M, "suppressed": K}`. Recipients on the project's suppression list are skipped without an SMTP attempt and counted separately in `suppressed` — they do **not** count toward `failed`.

## Broadcast to all subscribers

Send a template to **every active subscriber** in the project. The unsubscribe link is injected automatically per recipient.

::: code-group

```bash [cURL]
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/broadcast" \
  -H "Authorization: Bearer $YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"template_id": "YOUR_TEMPLATE_ID"}'
```

```js [JavaScript]
await fetch(`${YOUR_BASE_URL}/api/v1/projects/${YOUR_PROJECT_ID}/broadcast`, {
  method: 'POST',
  headers: {
    Authorization: `Bearer ${YOUR_API_KEY}`,
    'Content-Type': 'application/json',
  },
  body: JSON.stringify({ template_id: 'YOUR_TEMPLATE_ID' }),
})
```

```python [Python]
requests.post(
    f"{YOUR_BASE_URL}/api/v1/projects/{YOUR_PROJECT_ID}/broadcast",
    headers={"Authorization": f"Bearer {YOUR_API_KEY}"},
    json={"template_id": "YOUR_TEMPLATE_ID"},
).raise_for_status()
```

```java [Java]
var body = """
    {"template_id":"YOUR_TEMPLATE_ID"}
    """;
// Same HttpClient setup as the first example.
// POST to /projects/{YOUR_PROJECT_ID}/broadcast.
```

```csharp [.NET / C#]
await http.PostAsJsonAsync(
    $"projects/{YOUR_PROJECT_ID}/broadcast",
    new { template_id = "YOUR_TEMPLATE_ID" }
);
```

```php [PHP]
curl_setopt($ch, CURLOPT_URL, "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/broadcast");
curl_setopt($ch, CURLOPT_POSTFIELDS, json_encode(["template_id" => "YOUR_TEMPLATE_ID"]));
```

:::

Returns `{"sent": N, "failed": 0, "broadcast_id": "uuid"}` once the send has been enqueued for every active subscriber — `sent` is the number enqueued, `failed` is `0` at enqueue time, and `suppressed` is omitted until the worker runs. `broadcast_id` is the handle on the broadcast after that: the dashboard's **Broadcasts** tab (`GET /projects/{id}/broadcasts`) reads its `sent_count`, `failed_count` and `suppressed_count` as the worker drains the queue — that endpoint is cookie-only, so it is not callable with an API key. Broadcast is rate-limited to **5 calls per hour per project** to prevent runaway sends.

## Add a subscriber

::: tip Single or bulk adds with scoped API keys
Both `POST /api/v1/projects/{id}/subscribers` (single subscriber) and `POST /api/v1/projects/{id}/subscribers/import` (array of 1 to tens of thousands with MX/disposable validation) accept an API key carrying the `subscribers:write` scope. See the [scope matrix](./authentication#scopes-and-endpoints-that-accept-api-keys).
:::

::: code-group

```bash [cURL]
curl -X POST "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/subscribers/import" \
  -H "Authorization: Bearer $YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '[{"email":"user@example.com","name":"John Doe"}]'
```

```js [JavaScript]
const res = await fetch(
  `${YOUR_BASE_URL}/api/v1/projects/${YOUR_PROJECT_ID}/subscribers/import`,
  {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${YOUR_API_KEY}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify([{ email: 'user@example.com', name: 'John Doe' }]),
  }
)
if (!res.ok) throw new Error(await res.text())
const { imported, duplicates, syntax_invalid, no_mx, disposable, suppressed, rejected } = await res.json()
```

```python [Python]
res = requests.post(
    f"{YOUR_BASE_URL}/api/v1/projects/{YOUR_PROJECT_ID}/subscribers/import",
    headers={"Authorization": f"Bearer {YOUR_API_KEY}"},
    json=[{"email": "user@example.com", "name": "John Doe"}],
)
res.raise_for_status()
result = res.json()  # {imported, duplicates, syntax_invalid, no_mx, disposable, suppressed, rejected}
```

```java [Java]
var body = """
    [{"email":"user@example.com","name":"John Doe"}]
    """;

var req = HttpRequest.newBuilder()
    .uri(URI.create(YOUR_BASE_URL + "/api/v1/projects/" + YOUR_PROJECT_ID + "/subscribers/import"))
    .header("Authorization", "Bearer " + YOUR_API_KEY)
    .header("Content-Type", "application/json")
    .POST(HttpRequest.BodyPublishers.ofString(body))
    .build();

var res = HttpClient.newHttpClient().send(req, HttpResponse.BodyHandlers.ofString());
if (res.statusCode() >= 400) throw new RuntimeException(res.body());
```

```csharp [.NET / C#]
var res = await http.PostAsJsonAsync(
    $"projects/{YOUR_PROJECT_ID}/subscribers/import",
    new[] { new { email = "user@example.com", name = "John Doe" } }
);
res.EnsureSuccessStatusCode();
```

```php [PHP]
curl_setopt($ch, CURLOPT_URL, "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/subscribers/import");
curl_setopt($ch, CURLOPT_POSTFIELDS, json_encode([
    ["email" => "user@example.com", "name" => "John Doe"],
]));
$body   = curl_exec($ch);
$status = curl_getinfo($ch, CURLINFO_HTTP_CODE);
// Response: {"imported": n, "duplicates": n, "syntax_invalid": n, "no_mx": n, "disposable": n, "suppressed": n, "rejected": [...]}
```

:::

Returns `200` with `{imported, duplicates, syntax_invalid, no_mx, disposable, suppressed, rejected}`. `duplicates` are addresses already on the list; `rejected` is the per-row breakdown of rows that failed validation (disposable domain, bad MX, malformed). Pass a JSON array up to the 10 MiB global request body limit — for larger lists, chunk into multiple requests. See [Subscribers → Bulk import](./subscribers#bulk-import).

## List subscribers (paginated)

::: tip Cookie auth or `subscribers:read` API key
`GET /subscribers` accepts either a session cookie or an API key carrying the `subscribers:read` scope (see [Authentication → Scopes](./authentication#scopes-and-endpoints-that-accept-api-keys)). The examples below show cookie auth; you can swap `-b cookies.txt` / the `Cookie` header for `Authorization: Bearer YOUR_API_KEY`.
:::

::: code-group

```bash [cURL]
curl -G "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/subscribers" \
  -b cookies.txt \
  --data-urlencode "limit=100" \
  --data-urlencode "offset=0"
```

```js [JavaScript]
const accessToken = 'YOUR_ACCESS_TOKEN'

async function* paginate() {
  const limit = 100
  let offset = 0
  while (true) {
    const res = await fetch(
      `${YOUR_BASE_URL}/api/v1/projects/${YOUR_PROJECT_ID}/subscribers?limit=${limit}&offset=${offset}`,
      { headers: { Cookie: `access_token=${accessToken}` } }
    )
    const { subscribers, total } = await res.json()
    yield* subscribers
    offset += subscribers.length
    if (offset >= total || subscribers.length === 0) break
  }
}

for await (const sub of paginate()) {
  console.log(sub.email)
}
```

```python [Python]
ACCESS_TOKEN = "YOUR_ACCESS_TOKEN"

def all_subscribers():
    limit, offset = 100, 0
    while True:
        res = requests.get(
            f"{YOUR_BASE_URL}/api/v1/projects/{YOUR_PROJECT_ID}/subscribers",
            cookies={"access_token": ACCESS_TOKEN},
            params={"limit": limit, "offset": offset},
        )
        res.raise_for_status()
        page = res.json()
        yield from page["subscribers"]
        offset += len(page["subscribers"])
        if offset >= page["total"] or not page["subscribers"]:
            return

for sub in all_subscribers():
    print(sub["email"])
```

```java [Java]
// Requires Jackson (com.fasterxml.jackson.databind) for JSON parsing —
// the JDK has no built-in JSON. Gson works the same way.
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;

var mapper = new ObjectMapper();
var http = HttpClient.newHttpClient();
String accessToken = "YOUR_ACCESS_TOKEN";
int limit = 100, offset = 0;

while (true) {
    var req = HttpRequest.newBuilder()
        .uri(URI.create(YOUR_BASE_URL + "/api/v1/projects/" + YOUR_PROJECT_ID
                        + "/subscribers?limit=" + limit + "&offset=" + offset))
        .header("Cookie", "access_token=" + accessToken)
        .build();
    var res = http.send(req, HttpResponse.BodyHandlers.ofString());
    JsonNode page = mapper.readTree(res.body());
    JsonNode subs = page.get("subscribers");
    for (JsonNode sub : subs) {
        System.out.println(sub.get("email").asText());
    }
    offset += subs.size();
    if (offset >= page.get("total").asInt() || subs.isEmpty()) break;
}
```

```csharp [.NET / C#]
var accessToken = "YOUR_ACCESS_TOKEN";
int limit = 100, offset = 0;
while (true) {
    using var req = new HttpRequestMessage(
        HttpMethod.Get,
        $"projects/{YOUR_PROJECT_ID}/subscribers?limit={limit}&offset={offset}"
    );
    req.Headers.Add("Cookie", $"access_token={accessToken}");
    var res = await http.SendAsync(req);
    res.EnsureSuccessStatusCode();
    using var page = JsonDocument.Parse(await res.Content.ReadAsStringAsync());
    var root = page.RootElement;
    var subs = root.GetProperty("subscribers");
    foreach (var sub in subs.EnumerateArray()) {
        Console.WriteLine(sub.GetProperty("email").GetString());
    }
    offset += subs.GetArrayLength();
    if (offset >= root.GetProperty("total").GetInt32() || subs.GetArrayLength() == 0) break;
}
```

```php [PHP]
$accessToken = "YOUR_ACCESS_TOKEN";
$limit = 100; $offset = 0;
while (true) {
    curl_setopt($ch, CURLOPT_URL,
        "$YOUR_BASE_URL/api/v1/projects/$YOUR_PROJECT_ID/subscribers?limit=$limit&offset=$offset");
    curl_setopt($ch, CURLOPT_HTTPGET, true);
    curl_setopt($ch, CURLOPT_COOKIE, "access_token=$accessToken");
    $page = json_decode(curl_exec($ch), true);
    foreach ($page["subscribers"] as $sub) {
        echo $sub["email"] . "\n";
    }
    $offset += count($page["subscribers"]);
    if ($offset >= $page["total"] || empty($page["subscribers"])) break;
}
```

:::

The endpoint returns `{ "subscribers": [...], "total": N }`. Use `total` (not the page size) to decide when to stop — the last page may be smaller than `limit`.

## Verify webhook signatures

Every webhook delivery includes an `X-SendDock-Signature: t=<unix>,v1=<hex>` header. Recompute the HMAC over `<t>.<raw_body>` with your webhook's secret and compare in constant time. Reject anything older than ~5 minutes for replay protection.

The [Webhooks guide](../guide/webhooks#verifying-the-signature) has minimal Node.js, Go and Python versions. The implementations below add timestamp-skew protection (rejects anything older than 5 minutes) so a captured request can't be replayed indefinitely. cURL doesn't appear in this section because verification needs an HMAC computed at runtime — it's not something a request-only tool can do.

::: code-group

```js [JavaScript]
import crypto from 'node:crypto'

function verify(rawBody, header, secret, maxSkewSeconds = 300) {
  const parts = Object.fromEntries(
    header.split(',').map(p => p.split('=', 2))
  )
  const t = parts.t
  const sig = parts.v1
  if (!t || !sig) return false

  const now = Math.floor(Date.now() / 1000)
  if (Math.abs(now - parseInt(t, 10)) > maxSkewSeconds) return false

  const mac = crypto.createHmac('sha256', secret)
  mac.update(`${t}.`)
  mac.update(rawBody)
  const expected = mac.digest('hex')

  const expectedBuf = Buffer.from(expected, 'hex')
  const sigBuf = Buffer.from(sig, 'hex')
  return expectedBuf.length === sigBuf.length && crypto.timingSafeEqual(expectedBuf, sigBuf)
}
```

```python [Python]
import hmac, hashlib, time

def verify(raw_body: bytes, header: str, secret: str, max_skew_s: int = 300) -> bool:
    parts = dict(p.split("=", 1) for p in header.split(","))
    t, sig = parts.get("t", ""), parts.get("v1", "")
    if not t or not sig:
        return False
    if abs(time.time() - int(t)) > max_skew_s:
        return False
    signed = f"{t}.".encode() + raw_body
    expected = hmac.new(secret.encode(), signed, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, sig)
```

```java [Java]
import java.security.MessageDigest;
import java.time.Instant;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.util.HexFormat;

public boolean verify(byte[] rawBody, String header, String secret) throws Exception {
    var parts = header.split(",", 2);
    if (parts.length != 2) return false;
    var t   = parts[0].replaceFirst("^t=",  "");
    var sig = parts[1].replaceFirst("^v1=", "");

    long ts = Long.parseLong(t);
    if (Math.abs(Instant.now().getEpochSecond() - ts) > 300) return false;

    var mac = Mac.getInstance("HmacSHA256");
    mac.init(new SecretKeySpec(secret.getBytes(), "HmacSHA256"));
    mac.update((t + ".").getBytes());
    mac.update(rawBody);
    var expected = HexFormat.of().formatHex(mac.doFinal());

    return MessageDigest.isEqual(expected.getBytes(), sig.getBytes());
}
```

```csharp [.NET / C#]
using System.Security.Cryptography;
using System.Text;

bool Verify(byte[] rawBody, string header, string secret) {
    var parts = header.Split(',', 2);
    if (parts.Length != 2) return false;
    var t   = parts[0].Replace("t=",  "");
    var sig = parts[1].Replace("v1=", "");

    var ts = long.Parse(t);
    if (Math.Abs(DateTimeOffset.UtcNow.ToUnixTimeSeconds() - ts) > 300) return false;

    using var mac = new HMACSHA256(Encoding.UTF8.GetBytes(secret));
    var prefix = Encoding.UTF8.GetBytes(t + ".");
    mac.TransformBlock(prefix, 0, prefix.Length, null, 0);
    mac.TransformFinalBlock(rawBody, 0, rawBody.Length);
    var expected = Convert.ToHexString(mac.Hash!).ToLowerInvariant();

    return CryptographicOperations.FixedTimeEquals(
        Encoding.UTF8.GetBytes(expected),
        Encoding.UTF8.GetBytes(sig)
    );
}
```

```php [PHP]
function verify(string $rawBody, string $header, string $secret, int $maxSkew = 300): bool {
    $parts = [];
    foreach (explode(",", $header) as $part) {
        [$k, $v] = array_pad(explode("=", $part, 2), 2, "");
        $parts[$k] = $v;
    }
    $t   = $parts["t"]  ?? "";
    $sig = $parts["v1"] ?? "";
    if ($t === "" || $sig === "") return false;
    if (abs(time() - (int)$t) > $maxSkew) return false;

    $expected = hash_hmac("sha256", $t . "." . $rawBody, $secret);
    return hash_equals($expected, $sig);
}
```

:::

::: warning Read the raw body, not the parsed JSON
Most frameworks parse JSON automatically and lose insignificant whitespace, which breaks the HMAC. Capture the bytes **before** any parser touches them — `express.raw({ type: 'application/json' })` in Express, `await request.body()` in FastAPI, `Request.Body` (with `Request.EnableBuffering()` for repeated reads) in ASP.NET Core, `php://input` in PHP.
:::

## Errors

All errors return JSON of the shape `{"error": "human-readable message"}` with the appropriate HTTP status:

| Status | Meaning |
|---|---|
| `400` | Body fails validation. The error string usually points at the offending field. |
| `401` | Missing / wrong API key. Cookie session expired and refresh failed. |
| `402` | Pro feature requested without a valid Pro license. |
| `403` | The API key belongs to another project or lacks the required scope, or the user's workspace role lacks the required capability. |
| `404` | Project / template / subscriber not found. |
| `409` | Duplicate (e.g. subscriber email already exists). |
| `429` | Rate limited. Honor `Retry-After` (in seconds). |
| `5xx` | Server error. Retry with backoff. |

A suppressed recipient is **not** an error: `/send` answers `200` with `{"message": "suppressed", "suppressed": 1}` (or `{"sent": 0, "failed": 0, "suppressed": 1}` when sending by `subscriber_id`), `/send/batch` counts them in `suppressed`, and broadcasts report them asynchronously in `suppressed_count` via `GET /broadcasts`. The send is logged with status `suppressed` and no SMTP attempt happens.

## What's next

- The full request/response schema for every endpoint lives under [API Reference](./authentication).
- [Sending API](./sending) documents the three send shapes and the `data` variable substitution rules.
- [Webhooks](./webhooks) covers HMAC signing, retry policy and event types end-to-end.
- [API Keys](./api-keys) explains key creation, revocation and the `last_used_at` audit trail.
