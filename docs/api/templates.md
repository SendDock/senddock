# Templates API

Accepts both cookie authentication and scoped API keys (`templates:read` for `GET` endpoints, `templates:write` for mutations and cloning from the library). See [Authentication → Scopes](./authentication#scopes-and-endpoints-that-accept-api-keys).

## Create Template

```
POST /api/v1/projects/{id}/templates
```

```json
{
  "name": "Welcome Email",
  "subject": "Welcome {{name}}!",
  "html_body": "<h1>Hello {{name}}</h1>",
  "text_body": "Hello {{name}}",
  "type": "email"
}
```

Only `name` is required. `text_body` is optional: when it is empty or omitted, SendDock derives a plain-text version from `html_body` and stores it, so the response carries the generated text and every message ships both an HTML and a text part. A value you send is kept as authored. `subject` and `text_body` apply to `type: "email"` templates only.

**Response** `201`

```json
{
  "id": "uuid",
  "project_id": "uuid",
  "name": "Welcome Email",
  "subject": "Welcome {{name}}!",
  "html_body": "<h1>Hello {{name}}</h1>",
  "text_body": "Hello {{name}}",
  "type": "email",
  "created_at": "2026-01-01T00:00:00Z",
  "updated_at": "2026-01-01T00:00:00Z"
}
```

## Template types

`type` is `email` (default) or `page`, set at creation and immutable afterwards — any other value returns `400`.

- **`email`** templates are what you send: broadcasts, campaigns and the API's send endpoints accept only this type.
- **`page`** templates are rendered as web pages, currently for [branded unsubscribe pages](/api/projects#unsubscribe-page-template). They never appear in send-time template pickers.

Page HTML is sanitized before rendering: scripts, iframes, form elements and event-handler attributes are stripped. Style with inline `style` attributes or a `<style>` block — both are sanitized and preserved when the page renders. Available placeholders: `{{project_name}}`, `{{email}}`, `{{newsletter_name}}` (falls back to the project name on project-wide links), `{{confirm_button}}` (the unsubscribe action, injected automatically if omitted) and `{{unsubscribe_all_link}}`.

## List Templates

```
GET /api/v1/projects/{id}/templates
```

Returns an array of templates ordered by last updated.

## Get Template

```
GET /api/v1/projects/{id}/templates/{templateId}
```

## Update Template

```
PUT /api/v1/projects/{id}/templates/{templateId}
```

```json
{
  "name": "Welcome Email v2",
  "subject": "Welcome!",
  "html_body": "<h1>Hello {{name}}</h1><p>Welcome aboard.</p>",
  "text_body": ""
}
```

Sending an empty `text_body` asks SendDock to derive it from the new HTML; omit the field to get the same result.

## Delete Template

```
DELETE /api/v1/projects/{id}/templates/{templateId}
```

Returns `204 No Content`.

## List Template Library

```
GET /api/v1/projects/{id}/templates/library
```

Returns the available starter templates from the configured template library (`TEMPLATE_LIBRARY_URL`, cached in Redis for one hour). Requires `templates:read` when called with an API key.

```json
[
  {
    "id": "welcome-friendly",
    "name": "Friendly Welcome",
    "category": "welcome",
    "description": "Clean welcome email for new subscribers",
    "thumbnail_url": "https://raw.githubusercontent.com/...",
    "html_url": "https://raw.githubusercontent.com/...",
    "variables": ["name"]
  }
]
```

## Clone Template from Library

```
POST /api/v1/projects/{id}/templates/library/{libraryId}/use
```

Fetches the starter template HTML for `libraryId` and saves a new editable `email` template in the project. Returns `201 Created` with the created template object. Requires `templates:write` when called with an API key.
