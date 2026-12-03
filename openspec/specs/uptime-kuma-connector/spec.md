# uptime-kuma-connector Specification

## Purpose
Read an Uptime Kuma instance's monitors through its Prometheus `/metrics` endpoint, so that WiseLabz can document what is monitored, show the HTTPS certificates Uptime Kuma tracks, and compare monitoring coverage against other connectors.

## Requirements

### Requirement: Reading monitors
The `uptimekuma` connector SHALL read only `GET <url>/metrics`, sending the configured API key as the HTTP basic auth password when one is set. It SHALL report a 401 or 403 response as rejected credentials. It SHALL report a body as a malformed response when any non-comment line is not a valid Prometheus sample, or when the `monitor_status` metric family is absent.

#### Scenario: Instance with monitors
- **WHEN** `/metrics` reports `monitor_status` for three monitors
- **THEN** the snapshot SHALL hold three `monitor` entities with their name, type and status.

#### Scenario: Wrong URL
- **WHEN** the URL serves an HTML page with status 200
- **THEN** Test and Sync SHALL fail with a malformed response error.

#### Scenario: Fresh instance
- **WHEN** `/metrics` declares `monitor_status` but has no samples for it
- **THEN** Sync SHALL succeed with no entities and a section saying no active monitors were reported.

### Requirement: Monitor entities
Each monitor SHALL become a `monitor` entity. Its target SHALL come from `monitor_hostname` when that is set, and otherwise from the host of `monitor_url`. The label values `null`, `http://` and `https://` SHALL be treated as unset. An IP target SHALL be stored in the entity's IP field and any other target in its host name field, lowercased. Status values 0, 1, 2 and 3 SHALL map to `down`, `up`, `pending` and `maintenance`. Response times SHALL NOT be stored.

#### Scenario: Ping monitor on an address
- **WHEN** a ping monitor has `monitor_hostname="192.0.2.10"` and `monitor_url="https://"`
- **THEN** its entity SHALL have IP `192.0.2.10`, `target_is_ip` true and no `url` attribute.

#### Scenario: Two monitors with one name
- **WHEN** two monitors share a name and no `monitor_id` is exported
- **THEN** they SHALL get different external IDs that do not depend on the order of the series.

### Requirement: Certificate entities
For each distinct `host:port` of a monitor that reports `monitor_cert_days_remaining`, the connector SHALL emit one `certificate` entity with external ID `host:port`. Its `not_after` SHALL be 23:59:59 UTC on the day that lies the reported number of days after the sync day, in RFC 3339, so that days left computed on the sync day equal the reported count.

#### Scenario: Two monitors on one site
- **WHEN** an HTTP and a keyword monitor both check `https://wiki.example.lan` and report 42 days
- **THEN** the snapshot SHALL hold one certificate `wiki.example.lan:443` whose `not_after` is 23:59:59 UTC 42 days after the sync day.
