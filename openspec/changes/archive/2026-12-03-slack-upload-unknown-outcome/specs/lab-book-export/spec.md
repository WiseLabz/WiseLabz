## MODIFIED Requirements

### Requirement: Slack file upload configuration
The Slack notification channel SHALL accept an optional bot token and channel ID alongside its required incoming-webhook URL. The bot token SHALL be write-only: stored encrypted, never returned by the API, reported only as a set flag, kept when omitted on save and cleared when saved empty. Saving a Slack channel with only one of bot token or channel ID SHALL fail validation. With both set, a report Lab Book SHALL be uploaded to that channel as one message whose comment is the report summary, and the bot token SHALL be sent only to the Slack API, never to the returned upload URL. Without both, the summary SHALL go through the incoming webhook with a note that file upload needs a bot token and channel ID. If the upload definitely failed, meaning a step before completion failed or Slack rejected the completion, the summary SHALL go through the incoming webhook with a note that the upload failed. If the completion outcome is unknown, the system SHALL check whether the file is shared in the channel: a shared file counts as sent, a file reported as not shared falls back as a failed upload, and a check that cannot be completed counts as sent with a logged warning and no webhook message. Sending a Slack test SHALL, when a bot token is set, also verify the token and report an invalid one as a test failure.

#### Scenario: Upload with bot token
- **WHEN** a report with a Lab Book is delivered to a Slack channel with a bot token and channel ID
- **THEN** one Slack message in that channel carries the file with the summary as its comment, and no incoming-webhook message is sent

#### Scenario: No bot token
- **WHEN** a report with a Lab Book is delivered to a Slack channel without a bot token
- **THEN** the incoming webhook receives the summary with a note that file upload needs a bot token and channel ID

#### Scenario: Upload rejected
- **WHEN** Slack rejects the upload (for example a missing files:write scope or the bot is not in the channel)
- **THEN** the incoming webhook receives the summary with an upload-failed note and the delivery counts as sent

#### Scenario: Completion response lost after sharing
- **WHEN** Slack shares the file but the completion response times out or is lost
- **THEN** no incoming-webhook message is sent and the delivery counts as sent

#### Scenario: Completion outcome unknown and not shared
- **WHEN** the completion outcome is unknown and Slack reports the file as not shared in the channel
- **THEN** the incoming webhook receives the summary with an upload-failed note

#### Scenario: Completion outcome unverifiable
- **WHEN** the completion outcome is unknown and the share check fails (for example a missing files:read scope)
- **THEN** no incoming-webhook message is sent, the delivery counts as sent and a warning is logged

#### Scenario: Token never exposed
- **WHEN** an admin reads the notification configuration after saving a bot token
- **THEN** the response reports the token as set and contains neither the token nor its ciphertext

#### Scenario: Incomplete pair
- **WHEN** an admin saves a Slack channel with a channel ID but no bot token, or a bot token but no channel ID
- **THEN** the save is rejected with a validation error
