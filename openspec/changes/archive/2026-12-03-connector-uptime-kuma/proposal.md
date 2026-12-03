# Proposal

## Why

Uptime Kuma is close to universal in homelabs, but WiseLabz cannot see it (GitHub #503). Once its monitors are entities, WiseLabz can answer coverage questions no single tool answers: "which published service has no monitor?" and "which monitor points at an address nothing else knows any more?". Related clauses can already join one connector type to another. The second question needs a join against every other connector at once, and that is not possible yet.

## What Changes

- A read-only `uptimekuma` connector (category `monitoring`) reads `GET /metrics` with an API key sent as the basic auth password. It parses the Prometheus text format with a small built-in parser and adds no new dependency.
- It emits one `monitor` entity per active monitor: name, type, target (IP or host name), port, status (`up|down|pending|maintenance`), URL, certificate days remaining and certificate validity. Response time is not stored.
- It emits one `certificate` entity per distinct HTTPS `host:port`, with `not_after` derived from the days remaining. These certificates feed the expiring-certificates view and three new Uptime Kuma rules in the Certificate expiry pack.
- Network discovery recognises Uptime Kuma on port 3001 through `GET /api/entry-page`.
- Compliance related clauses accept connector type `*` with entity kind `*`. The clause matches entities of any kind from every connector type except the rule's own. It allows no conditions and joins only on a typed field.
- A new opt-in **Uptime coverage** pack has four rules: NPM proxy hosts, Traefik routers and Caddy routes with no matching monitor, and monitors whose IP target no other connector reports.
- Web: the rule editor offers "Any other service" for a related clause.

Not in this change: alias-aware host name joins, writing to Uptime Kuma (creating or pausing monitors), status pages, maintenance windows, and response-time history.

## Capabilities

### New Capabilities

- `uptime-kuma-connector`
- `compliance-related-clauses`: only the any-connector behaviour is specified here. The existing single-type behaviour is unchanged and is not yet specified.

### Modified Capabilities

- `network-discovery`: Uptime Kuma joins the discoverable products.
