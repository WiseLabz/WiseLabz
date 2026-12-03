## Why

`files.completeUploadExternal` posts the Slack file message. When Slack accepts it but the response is lost, the sender falls back to webhook text, so the channel shows the report twice and one copy says the file is missing (#744).

## What Changes

- An upload falls back to webhook text only when Slack definitely did not share the file.
- When the completion outcome is unknown, WiseLabz checks `files.info` before deciding. If that check fails too, the delivery counts as sent and a warning is logged.
- `files:read` is added to the Slack scopes the setup asks for, alongside `files:write`.

## Capabilities

### New Capabilities

### Modified Capabilities

- `lab-book-export`: Slack upload failure handling distinguishes rejected from unknown outcomes.

## Impact

`backend/internal/notifications/channels.go` and its tests, `docs/REPORTS.md`, `docs/NOTIFICATIONS.md`. No API or schema change. Existing Slack apps need `files:read` added and a reinstall to use the check.
