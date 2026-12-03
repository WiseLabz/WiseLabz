# Design

## Reading Uptime Kuma

`/metrics` is the only documented, key-authenticated read API. The Socket.IO API needs the account password and a long-lived socket. The metrics carry `monitor_name`, `monitor_type`, `monitor_url`, `monitor_hostname` and `monitor_port` labels, and `monitor_id` where the version exports it. Uptime Kuma writes `null` for unset labels and `https://` as the URL of non-HTTP monitors, so both are treated as empty.

A body is accepted only if every non-comment line is a valid sample and the `monitor_status` family is present, either as a `# TYPE` line or as a sample. HTML, JSON or another exporter's output is therefore a malformed response, not an empty instance.

## Identity

The external ID is `ScopedExternalID("uptimekuma", url, monitor_id)` when the ID is exported. Otherwise the monitor name stands in for the ID, and a short hash of the identifying labels is appended when names repeat. Without an ID, a rename produces a new entity, and identity reconciliation then treats it as a new object.

## Certificates

Uptime Kuma exports only whole days remaining. `not_after` is 23:59:59 UTC on (sync day + days). It changes at most once a day and lands on the right date. Days left computed from it on the sync day then equal Uptime Kuma's count. With midnight instead, the floored count would be one lower. Checked live: a 38-day certificate expiring at 2027-01-10T16:01Z is derived as 2027-01-10T23:59:59Z. Certificates are deduplicated by `host:port`. Their external ID is `host:port`, the same form the TLS probe uses, so the two link to each other.

## Any-connector clause

The `*` sentinel keeps the `connectorType` field a plain string, so the API and generated client keep their shape. The rule's own type is excluded so that a monitor never matches itself. Attribute joins and clause conditions are rejected because attribute names differ per connector type. `compliance.RelatedTypes` expands the clauses into the connector types to load, and `compliance.ReadsType` tells the quality checker when a sync of one type must re-evaluate the rule. Both the rule preview API and the quality checker use the same expansion. A `*` clause is skipped only when no other connector type has a snapshot.
