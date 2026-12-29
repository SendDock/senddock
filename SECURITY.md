# Security Policy

## Supported Versions

SendDock is pre-1.0. Security fixes ship on the current minor release series. Older minor series do not receive backports.

| Version | Supported |
|---|---|
| `0.8.x` / `0.9.x` | Yes |
| `< 0.8.0` | No |

## Reporting a Vulnerability

Do not open a public GitHub issue for a security vulnerability.

Report vulnerabilities privately through one of these channels:

- **GitHub Private Vulnerability Reporting:** [Open a private advisory](https://github.com/SendDock/senddock/security/advisories/new)
- **Email:** `security@senddock.dev`

Include in your report:

1. Affected version or commit hash, and deployment mode (`self-hosted` or `cloud`).
2. The endpoint, component, or configuration involved.
3. Minimal steps, HTTP request, or proof-of-concept to reproduce the issue.

## Response Timeline

- **Acknowledgment:** within 48 hours.
- **Triage and remediation plan:** within 7 days.
- **Fix and disclosure:** once a patch release and updated container image (`ghcr.io/senddock/senddock`) are published, we publish the advisory and credit the reporter unless anonymity is requested.

## Scope

This policy covers:

- `SendDock/senddock` (Core backend, dashboard frontend, container image, and installer)
- `SendDock/senddock-pro` (Pro and Cloud extensions)
- `SendDock/senddock-js` (`@senddock/sdk`)
- Managed cloud infrastructure at `senddock.dev` and `app.senddock.dev`
