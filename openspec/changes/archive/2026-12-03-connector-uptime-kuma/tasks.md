# Tasks

## 1. Connector

- [x] 1.1 Prometheus text parser with escapes, timestamps and strict rejection of non-exposition bodies
- [x] 1.2 `uptimekuma` connector: schema, basic-auth API key, Validate/Fetch, monitor and certificate entities, attribute catalog
- [x] 1.3 Registration in `connector/all`, the failure contract, and the pinned type and category lists
- [x] 1.4 Discovery hint on port 3001 with cross-match fixtures, plus docs/NETWORK_DISCOVERY.md
- [x] 1.5 Check the entry-page probe, auth and an empty /metrics against a live Uptime Kuma 1.23.17, and add its fixture
- [x] 1.6 Check monitor labels against a live instance with an active HTTPS monitor (v1.23.17: no `monitor_id`, `"null"` placeholders), and anchor certificate `not_after` to the end of the day so days left match Uptime Kuma

## 2. Compliance

- [x] 2.1 `*` related clause: validation, evaluation, skip semantics
- [x] 2.2 Shared `RelatedTypes`/`ReadsType` helpers used by the rule preview API and the quality checker
- [x] 2.3 Uptime coverage pack, Uptime Kuma rules in Certificate expiry, and a test that every pack validates against the real catalog
- [x] 2.4 OpenAPI description of the sentinel and the regenerated client

## 3. Web

- [x] 3.1 "Any other service" option in the related-clause editor: kind fixed, conditions hidden, typed join fields only
- [x] 3.2 en and pt-BR strings and a RulesPage test

## 4. Docs

- [x] 4.1 docs/connectors/UPTIME_KUMA.md, README row, CHANGELOG

## 5. Manual checks

- [x] 5.1 Against the user's instance: Test passes, and Sync lists the monitor and its certificate
- [x] 5.2 Install Uptime coverage and confirm the findings are plausible
