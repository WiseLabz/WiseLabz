# Spec Delta

## MODIFIED Requirements

### Requirement: Discoverable products
A scan SHALL look for these connector types on these ports and no others: Proxmox VE (8006), Proxmox Backup Server (8007), Home Assistant (8123), Portainer (9443), UniFi (8443), AdGuard Home (3000), Traefik (8080), Docker (2375), Caddy (2019), Nginx Proxy Manager (81), Uptime Kuma (3001), and pfSense, OPNsense, TrueNAS and Pi-hole (80 and 443). Connector types for hosted services, custom REST, DNS resolver and TLS probe SHALL never be reported.

#### Scenario: Port outside the list
- **WHEN** an address in the range listens only on port 22
- **THEN** no connection SHALL be made to port 22 and the address SHALL NOT appear in the result.

#### Scenario: Uptime Kuma
- **WHEN** an address answers `GET /api/entry-page` on port 3001 with a JSON object whose `type` is `entryPage` and that has an `entryPage` field
- **THEN** it SHALL be reported as an `uptimekuma` candidate with URL `http://<address>:3001`.
