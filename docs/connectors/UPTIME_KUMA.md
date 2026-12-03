# Uptime Kuma connector

The Uptime Kuma connector reads the monitors of an [Uptime Kuma](https://github.com/louislam/uptime-kuma)
instance. Each sync records one `monitor` entity per active monitor, with its
type, target and last status. It also records one `certificate` entity per HTTPS
endpoint whose certificate Uptime Kuma tracks. The connector is read-only, and
its category is `monitoring`.

## Configuration

| Field | Meaning |
|---|---|
| `url` | Base URL of the Uptime Kuma web interface, for example `http://uptime-kuma.example.lan:3001`. |
| `api_key` | An Uptime Kuma API key. Leave it empty only when Uptime Kuma runs with authentication disabled. |
| `verify_tls` | Verify the server certificate when the URL uses HTTPS. On by default. |

To create an API key in Uptime Kuma, open **Settings → API Keys**, choose **Add API Key**, and
copy the key that starts with `uk`. The key is shown only once. WiseLabz stores it encrypted.

## What is read

The connector sends one `GET /metrics` request per sync, with the API key as the
HTTP basic auth password. It reads the Prometheus metrics Uptime Kuma exports for each monitor:

- `monitor_status`: up, down, pending or maintenance.
- `monitor_cert_days_remaining` and `monitor_cert_is_valid`, for HTTPS monitors.
- `app_version`, recorded as the `uptimekuma_version` snapshot metadata.

Response times are not stored. They change on every check and would make
every snapshot look changed.

A 401 or 403 response is reported as rejected credentials. A response that is not
Prometheus text, or that lacks `monitor_status` (for example, the URL points at
another exporter or a login page), is reported as a malformed response.

### Limits of `/metrics`

- **Paused monitors are not exported.** Uptime Kuma removes a monitor's series
  when it is paused, so a paused monitor disappears from the snapshot until it is
  resumed.
- **A new monitor appears after its first check.** Series are written on each heartbeat.
- **Renames in Uptime Kuma 1.x.** Version 1 identifies a series by the monitor's
  name and target, so a renamed or retargeted monitor can be reported under both its old and new
  labels until Uptime Kuma restarts.

## Entities

### `monitor`

The entity name is the monitor name. When Uptime Kuma exports a `monitor_id`
label, the external ID is built from that ID. Otherwise it is built from the
monitor name, with a short suffix when two monitors share a name.

The target comes from `monitor_hostname` (ping, port, DNS and similar monitors), or
otherwise from the host of `monitor_url` (HTTP, keyword and JSON-query monitors).
An IP address is stored in the entity's IP field and a host name in its host name
field. Both are lowercased. Push, group and Docker monitors have no target.

| Attribute | Type | Meaning |
|---|---|---|
| `type` | string | Monitor type (`http`, `keyword`, `ping`, `port`, `dns`, `push`, ...). |
| `status` | string | `up`, `down`, `pending`, `maintenance`, or `unknown`. |
| `url` | string | The monitored URL, for URL-based monitors. |
| `target` | string | The host name or IP address being checked. |
| `target_is_ip` | boolean | Whether the target is an IP address. |
| `port` | number | The port checked, when known. HTTPS URLs without a port use 443, and HTTP URLs use 80. |
| `cert_days_remaining` | number | Days until the certificate expires, as reported by Uptime Kuma. Negative once it has expired. |
| `cert_valid` | boolean | Whether Uptime Kuma considers the certificate valid. |

### `certificate`

There is one certificate per distinct `host:port` across all HTTPS monitors, so two monitors on the same
site share a certificate. Its attributes are `host`, `port`, `valid`, and `not_after`.

Uptime Kuma reports whole days remaining, not an expiry date. `not_after` is
therefore set to 23:59:59 UTC on the day that many days after the sync day. The date is
right, but the time of day is not. On the sync day, the days left that WiseLabz shows match
Uptime Kuma's count. For an exact expiry time, add the endpoint to a [TLS Probe](TLS_PROBE.md).

These certificates appear in the expiring-certificates view, and the **Certificate
expiry** compliance pack includes 30-, 7- and 1-day rules for them.

## Uptime coverage pack

The **Uptime coverage** compliance pack checks monitoring coverage against the
other connectors:

| Rule | Finds |
|---|---|
| NPM proxy host has no Uptime Kuma monitor | Enabled proxy hosts whose host name no monitor targets. |
| Traefik router has no Uptime Kuma monitor | Enabled, non-internal `Host(...)` routers whose host name no monitor targets. |
| Caddy route has no Uptime Kuma monitor | Routes with host matchers whose host name no monitor targets. |
| Uptime Kuma monitor targets an unknown IP address | Monitors on an IP address that no other connector reports on any entity. |

The last rule uses a related clause with connector type `*`, which matches
entities of any kind from every connector type other than the rule's own. A
rule is skipped while it has no data to compare with. The coverage rules are skipped until an Uptime Kuma connector has synced,
and the IP rule is skipped until at least one other connector has synced.

Host names are compared without regard to case, and only against an entity's primary host
name. A monitor that targets one of a proxy host's alias domains therefore does not count
as coverage for it.
