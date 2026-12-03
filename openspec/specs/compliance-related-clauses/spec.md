# compliance-related-clauses Specification

## Purpose
Let a compliance rule require or forbid matching entities from other connectors. This spec currently covers the any-connector clause; the single-type clause predates it and is not yet specified here.

## Requirements

### Requirement: Any-connector related clause
A related clause with connector type `*` SHALL match entities of any kind from every connector type except the rule's own. Such a clause SHALL have entity kind `*` and no conditions, and its related join field SHALL be one of `external_id`, `name`, `ip`, `hostname` or `mac`. Any other form SHALL be rejected with a field error. The rule SHALL be skipped when no connector type other than its own has a snapshot. A new snapshot of any connector type other than the rule's own SHALL cause the rule to be re-evaluated.

#### Scenario: Address known elsewhere
- **WHEN** a monitor on `192.0.2.10` is checked by a rule that requires a `*` entity joined on `ip`, and a Proxmox VM has IP `192.0.2.10`
- **THEN** the monitor SHALL NOT be reported.

#### Scenario: Only the rule's own connector knows the address
- **WHEN** the only other entity with that IP comes from the same connector type as the rule
- **THEN** the monitor SHALL be reported.

#### Scenario: Conditions on an any-connector clause
- **WHEN** a rule is saved with a `*` clause that has a condition
- **THEN** the save SHALL be rejected with a field error on `related[0].conditions`.
