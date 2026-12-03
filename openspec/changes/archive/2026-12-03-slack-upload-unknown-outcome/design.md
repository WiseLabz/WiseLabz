## Context

The upload has three calls; only the third, `files.completeUploadExternal`, makes the file visible. Failures before it are always safe to fall back from. This replaces the "any failure falls back" rule of `report-lab-book-file-delivery` for the third call only.

## Decisions

- **Unknown outcome** is a transport error or timeout, a 5xx, or a 2xx body that does not decode. `ok:false` and other non-2xx statuses (including 429) are rejections: Slack refused the request.
- **Verification** uses `files.info` on the file ID and looks for the channel ID in `shares`, `channels`, `groups` and `ims`.
- **An unverifiable outcome counts as sent.** A missing report is possible but logged; a duplicate that claims the file is missing is what #744 reports.
- **`files:read` is requested but not enforced.** Setup hints and docs list it with `files:write`. Existing bots without it keep uploading; their unknown outcomes are unverifiable.

## Risks / Trade-offs

- [Without `files:read`, a completion that never reached Slack is counted as sent] -> warning log; setup asks for the scope.
- [Slack shares the file after `files.info` answered "not shared"] -> a duplicate is still possible in that window. A single check is kept rather than polling.
