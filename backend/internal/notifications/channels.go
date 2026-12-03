package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/WiseLabz/wiselabz/internal/connector"
)

// defaultNtfyServer is used when a channel's config omits "url". It and telegramAPIBase are vars
// only so tests can point them at a local server instead of the public services.
var defaultNtfyServer = "https://ntfy.sh"

// telegramAPIBase is the Telegram Bot API base URL; the bot token (channel secret) is appended.
var telegramAPIBase = "https://api.telegram.org/bot"

// pushoverAPIURL is the Pushover messages endpoint; a var only so tests can point it at a local server.
var pushoverAPIURL = "https://api.pushover.net/1/messages.json"

// smtpTimeout bounds SMTP dial, handshake and send.
const smtpTimeout = 10 * time.Second

// Attachment is an optional portable file delivered alongside report text.
type Attachment struct {
	Filename, ContentType string
	Data                  []byte
}

// channelSender sends title/message to one channel type using its resolved config and decrypted
// secret (signing secret, bot token, or SMTP password depending on channel type — see each
// implementation). It returns a non-URL-leaking error on failure.
type channelSender func(ctx context.Context, cfg channelCfg, secret, title, message string, attachments ...*Attachment) error

// channelSenders maps every externally-delivered channel type to its sender. Adding a channel type
// means adding an entry here plus (if it should appear in the config UI) NotificationChannelType in
// docs/openapi.yaml — the dispatcher and retry machinery need no changes.
var channelSenders = map[string]channelSender{
	"webhook":  sendGenericWebhookChannel,
	"discord":  sendDiscordChannel,
	"slack":    defaultSlack.sendChannel,
	"ntfy":     sendNtfyChannel,
	"telegram": sendTelegramChannel,
	"smtp":     sendSMTPChannel,
	"gotify":   sendGotifyChannel,
	"pushover": sendPushoverChannel,
	"matrix":   sendMatrixChannel,
	"apprise":  sendAppriseChannel,
}

// webhookPayload shapes a title/message pair into the generic webhook body.
func webhookPayload(title, message string) any {
	return map[string]string{"title": title, "message": message}
}

// discordPayload shapes a title/message pair into a Discord incoming-webhook body using an
// embed, matching how Discord clients render structured notifications.
func discordPayload(title, message string) any {
	return map[string]any{
		"embeds": []map[string]string{{"title": title, "description": message}},
	}
}

// slackPayload shapes a title/message pair into a Slack incoming-webhook body.
func slackPayload(title, message string) any {
	return map[string]string{"text": fmt.Sprintf("*%s*\n%s", title, message)}
}

func sendGenericWebhookChannel(ctx context.Context, cfg channelCfg, secret, title, message string, attachments ...*Attachment) error {
	rawURL, _ := cfg.Config["url"].(string)
	if rawURL == "" {
		return errors.New("webhook url not configured")
	}
	attachment, message := attachmentForChannel("webhook", message, attachments)
	if attachment == nil {
		return sendWebhook(ctx, rawURL, secret, webhookPayload(title, message))
	}
	payload := map[string]any{"title": title, "message": message, "attachments": []map[string]any{{
		"filename": attachment.Filename, "contentType": attachment.ContentType,
		"size": len(attachment.Data), "sha256": fmt.Sprintf("%x", sha256.Sum256(attachment.Data)),
		"data": base64.StdEncoding.EncodeToString(attachment.Data),
	}}}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	headers := signedHeaders(secret, body)
	headers["Content-Type"] = "application/json"
	return doFileHTTPRequest(ctx, rawURL, headers, body)
}

func sendDiscordChannel(ctx context.Context, cfg channelCfg, secret, title, message string, attachments ...*Attachment) error {
	rawURL, _ := cfg.Config["url"].(string)
	if rawURL == "" {
		return errors.New("discord url not configured")
	}
	attachment, message := attachmentForChannel("discord", message, attachments)
	if attachment == nil {
		return sendWebhook(ctx, rawURL, secret, discordPayload(title, message))
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	payload, err := json.Marshal(discordPayload(title, message))
	if err != nil {
		return err
	}
	if err = writer.WriteField("payload_json", string(payload)); err != nil {
		return err
	}
	part, err := writer.CreateFormFile("files[0]", attachment.Filename)
	if err != nil {
		return err
	}
	if _, err = part.Write(attachment.Data); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	headers := signedHeaders(secret, body.Bytes())
	headers["Content-Type"] = writer.FormDataContentType()
	return doFileHTTPRequest(ctx, rawURL, headers, body.Bytes())
}

// SlackSender sends Slack notifications using the specified Slack API endpoint.
type SlackSender struct{ base string }

// NewSlackSender creates a sender for a Slack API endpoint.
func NewSlackSender(base string) *SlackSender {
	if base == "" {
		base = "https://slack.com/api"
	}
	return &SlackSender{base: base}
}

var defaultSlack = NewSlackSender("")

func (s *SlackSender) sendChannel(ctx context.Context, cfg channelCfg, secret, title, message string, attachments ...*Attachment) error {
	rawURL, _ := cfg.Config["url"].(string)
	if rawURL == "" {
		return errors.New("slack url not configured")
	}
	attachment, message := attachmentForChannel("slack", message, attachments)
	if attachment != nil {
		channelID, _ := cfg.Config["channelId"].(string)
		if cfg.BotToken == "" || channelID == "" {
			message += "\n\nLab Book omitted: Slack file upload needs a bot token and channel ID."
		} else if err := s.uploadFile(ctx, cfg.BotToken, channelID, title, message, attachment); err != nil {
			slog.Warn("Slack file upload failed; sending report text", "error", err)
			message += "\n\nLab Book omitted: Slack upload failed."
		} else {
			return nil
		}
	}
	return sendWebhook(ctx, rawURL, secret, slackPayload(title, message))
}

// Slack error codes are identifiers; reject arbitrary response text that could echo credentials.
var slackErrorCode = regexp.MustCompile(`^[a-z_]+$`)

type slackResponse struct {
	OK        bool      `json:"ok"`
	Error     string    `json:"error"`
	UploadURL string    `json:"upload_url"`
	FileID    string    `json:"file_id"`
	File      slackFile `json:"file"`
}

// slackFile lists where a files.info file has been shared.
type slackFile struct {
	Channels []string                              `json:"channels"`
	Groups   []string                              `json:"groups"`
	IMs      []string                              `json:"ims"`
	Shares   map[string]map[string]json.RawMessage `json:"shares"`
}

func (f slackFile) sharedIn(channelID string) bool {
	for _, byChannel := range f.Shares {
		if _, ok := byChannel[channelID]; ok {
			return true
		}
	}
	return slices.Contains(f.Channels, channelID) || slices.Contains(f.Groups, channelID) || slices.Contains(f.IMs, channelID)
}

// errSlackNoAnswer marks a call whose outcome is unknown: Slack may have processed it.
var errSlackNoAnswer = errors.New("outcome unknown")

// maxSlackResponseBytes leaves room for the content preview files.info returns for text files.
const maxSlackResponseBytes = 1 << 20

func (s *SlackSender) api(ctx context.Context, token, method string, form url.Values) (slackResponse, error) {
	var result slackResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.base, "/")+"/"+method, strings.NewReader(form.Encode()))
	if err != nil {
		return result, errors.New("slack: invalid API request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := webhookClient.Do(req)
	if err != nil {
		return result, fmt.Errorf("slack: API request failed: %w", errSlackNoAnswer)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode >= 500 {
		return result, fmt.Errorf("slack: API returned status %d: %w", resp.StatusCode, errSlackNoAnswer)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("slack: API returned status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSlackResponseBytes)).Decode(&result); err != nil {
		return result, fmt.Errorf("slack: invalid API response: %w", errSlackNoAnswer)
	}
	if !result.OK {
		code := "request_failed"
		if slackErrorCode.MatchString(result.Error) && !strings.Contains(result.Error, token) {
			code = result.Error
		}
		return result, fmt.Errorf("slack: %s", code)
	}
	return result, nil
}

// uploadSlackFile returns an error only when the file was not shared, so the caller can
// fall back to text without posting the report twice.
func (s *SlackSender) uploadFile(ctx context.Context, token, channelID, title, message string, attachment *Attachment) error {
	result, err := s.api(ctx, token, "files.getUploadURLExternal", url.Values{
		"filename": {attachment.Filename}, "length": {strconv.Itoa(len(attachment.Data))},
	})
	if err != nil {
		return err
	}
	if result.UploadURL == "" || result.FileID == "" {
		return errors.New("slack: incomplete upload response")
	}
	if err := doFileHTTPRequest(ctx, result.UploadURL, map[string]string{"Content-Type": "application/octet-stream"}, attachment.Data); err != nil {
		return errors.New("slack: file upload failed")
	}
	files, err := json.Marshal([]map[string]string{{"id": result.FileID, "title": attachment.Filename}})
	if err != nil {
		return fmt.Errorf("slack: encode files: %w", err)
	}
	_, err = s.api(ctx, token, "files.completeUploadExternal", url.Values{
		"files": {string(files)}, "channel_id": {channelID}, "initial_comment": {fmt.Sprintf("*%s*\n%s", title, message)},
	})
	if !errors.Is(err, errSlackNoAnswer) {
		return err
	}
	// Completion posts the message, so check before reporting failure. files.info needs the
	// files:read scope, which bots set up before it was requested may lack. Checked once: a share landing later can still duplicate.
	info, checkErr := s.api(ctx, token, "files.info", url.Values{"file": {result.FileID}})
	if checkErr != nil {
		slog.Warn("Slack file share unconfirmed; counting report as sent", "error", err, "check_error", checkErr)
		return nil
	}
	if !info.File.sharedIn(channelID) {
		return err
	}
	return nil
}

// sendNtfyChannel POSTs the message body to <server>/<topic> using ntfy's publish-by-HTTP API
// (https://docs.ntfy.sh/publish/). Title/priority/tags ride as headers rather than in the body,
// per ntfy convention.
func sendNtfyChannel(ctx context.Context, cfg channelCfg, _, title, message string, _ ...*Attachment) error {
	server, _ := cfg.Config["url"].(string)
	if server == "" {
		server = defaultNtfyServer
	}
	topic, _ := cfg.Config["topic"].(string)
	if topic == "" {
		return errors.New("ntfy topic not configured")
	}
	fullURL := strings.TrimRight(server, "/") + "/" + url.PathEscape(topic)

	headers := map[string]string{"Content-Type": "text/plain; charset=utf-8"}
	if title != "" {
		headers["X-Title"] = title
	}
	if priority, _ := cfg.Config["priority"].(string); priority != "" {
		headers["X-Priority"] = priority
	}
	if tags, _ := cfg.Config["tags"].(string); tags != "" {
		headers["X-Tags"] = tags
	}
	return doHTTPRequest(ctx, fullURL, headers, []byte(message))
}

// sendTelegramChannel posts to the Telegram Bot API's sendMessage method. The bot token rides in
// the channel's shared "secret"/secretEncrypted field, same as webhook/Discord/Slack signing
// secrets — it's just as sensitive and reuses the same encrypted-at-rest storage.
func sendTelegramChannel(ctx context.Context, cfg channelCfg, secret, title, message string, _ ...*Attachment) error {
	if secret == "" {
		return errors.New("telegram bot token not configured")
	}
	chatID, _ := cfg.Config["chatId"].(string)
	if chatID == "" {
		return errors.New("telegram chat id not configured")
	}
	body, err := json.Marshal(map[string]string{
		"chat_id":    chatID,
		"text":       fmt.Sprintf("*%s*\n%s", title, message),
		"parse_mode": "Markdown",
	})
	if err != nil {
		return err
	}
	return doHTTPRequest(ctx, telegramAPIBase+secret+"/sendMessage",
		map[string]string{"Content-Type": "application/json"}, body)
}

// sendGotifyChannel POSTs to <server>/message with the app token (channel secret) in the
// X-Gotify-Key header, so the token never appears in a URL or error.
func sendGotifyChannel(ctx context.Context, cfg channelCfg, secret, title, message string, _ ...*Attachment) error {
	server, _ := cfg.Config["url"].(string)
	if server == "" {
		return errors.New("gotify url not configured")
	}
	if secret == "" {
		return errors.New("gotify app token not configured")
	}
	payload := map[string]any{"title": title, "message": message}
	if p, ok := cfg.Config["priority"].(float64); ok {
		payload["priority"] = int(p)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return doHTTPRequest(ctx, strings.TrimRight(server, "/")+"/message",
		map[string]string{"Content-Type": "application/json", "X-Gotify-Key": secret}, body)
}

// sendPushoverChannel posts to the Pushover messages API. The application token rides in the
// channel secret; the recipient user/group key is the "userKey" config field.
func sendPushoverChannel(ctx context.Context, cfg channelCfg, secret, title, message string, _ ...*Attachment) error {
	if secret == "" {
		return errors.New("pushover app token not configured")
	}
	userKey, _ := cfg.Config["userKey"].(string)
	if userKey == "" {
		return errors.New("pushover user key not configured")
	}
	form := url.Values{"token": {secret}, "user": {userKey}, "title": {title}, "message": {message}}
	if device, _ := cfg.Config["device"].(string); device != "" {
		form.Set("device", device)
	}
	if p, ok := cfg.Config["priority"].(float64); ok {
		form.Set("priority", strconv.Itoa(int(p)))
	}
	return doHTTPRequest(ctx, pushoverAPIURL,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
}

// matrixTxnCounter makes each Matrix send transaction ID unique within the process.
var matrixTxnCounter atomic.Uint64

// sendMatrixChannel sends an m.room.message via the Matrix client-server API. The access token
// (channel secret) goes in the Authorization header. Matrix requires PUT with a transaction ID.
func sendMatrixChannel(ctx context.Context, cfg channelCfg, secret, title, message string, _ ...*Attachment) error {
	homeserver, _ := cfg.Config["url"].(string)
	roomID, _ := cfg.Config["roomId"].(string)
	if homeserver == "" || roomID == "" {
		return errors.New("matrix homeserver url or room id not configured")
	}
	if secret == "" {
		return errors.New("matrix access token not configured")
	}
	body, err := json.Marshal(map[string]string{"msgtype": "m.text", "body": title + "\n" + message})
	if err != nil {
		return err
	}
	txn := fmt.Sprintf("wiselabz-%d-%d", time.Now().UnixNano(), matrixTxnCounter.Add(1))
	fullURL := strings.TrimRight(homeserver, "/") + "/_matrix/client/v3/rooms/" + url.PathEscape(roomID) +
		"/send/m.room.message/" + url.PathEscape(txn)
	return doHTTPRequestMethod(ctx, http.MethodPut, fullURL,
		map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + secret}, body)
}

// sendAppriseChannel POSTs to an Apprise API server. With a "configKey" it uses the persistent
// store endpoint /notify/<key>; otherwise it needs "urls" (comma-separated Apprise service URLs)
// and uses the stateless /notify endpoint. The optional secret is sent as a Bearer token for
// reverse-proxied servers that require one.
func sendAppriseChannel(ctx context.Context, cfg channelCfg, secret, title, message string, _ ...*Attachment) error {
	server, _ := cfg.Config["url"].(string)
	if server == "" {
		return errors.New("apprise url not configured")
	}
	endpoint := strings.TrimRight(server, "/") + "/notify"
	payload := map[string]string{"title": title, "body": message}
	if key, _ := cfg.Config["configKey"].(string); key != "" {
		endpoint += "/" + url.PathEscape(key)
		if tag, _ := cfg.Config["tag"].(string); tag != "" {
			payload["tag"] = tag
		}
	} else if urls, _ := cfg.Config["urls"].(string); urls != "" {
		payload["urls"] = urls
	} else {
		return errors.New("apprise config key or urls not configured")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	headers := map[string]string{"Content-Type": "application/json"}
	if secret != "" {
		headers["Authorization"] = "Bearer " + secret
	}
	return doHTTPRequest(ctx, endpoint, headers, body)
}

// sendSMTPChannel sends title/message as a plain-text email over SMTP with opportunistic
// STARTTLS. The dial goes through the same SSRF-guarded dialer as the HTTP channels, since the
// host is admin-configured and could otherwise be pointed at internal services. The password (if
// any) rides in the channel's shared "secret"/secretEncrypted field.
func sendSMTPChannel(ctx context.Context, cfg channelCfg, secret, title, message string, attachments ...*Attachment) error {
	host, _ := cfg.Config["host"].(string)
	from, _ := cfg.Config["from"].(string)
	toRaw, _ := cfg.Config["to"].(string)
	if host == "" || from == "" || toRaw == "" {
		return errors.New("smtp not fully configured")
	}
	recipients := splitRecipients(toRaw)
	if len(recipients) == 0 {
		return errors.New("smtp: no valid recipients")
	}

	port := 587
	if p, ok := cfg.Config["port"].(float64); ok && p > 0 {
		port = int(p)
	}
	username, _ := cfg.Config["username"].(string)

	deadline := time.Now().Add(smtpTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}

	dialer := connector.GuardedDialer(smtpTimeout)
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return redactURLError(err)
	}
	defer conn.Close() //nolint:errcheck
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("smtp connect: %w", err)
	}
	defer c.Close() //nolint:errcheck

	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if username != "" && secret != "" {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(smtp.PlainAuth("", username, secret, host)); err != nil {
				return fmt.Errorf("smtp auth: %w", err)
			}
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range recipients {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt to: %w", err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(buildEmailMessage(from, recipients, title, message, attachments...)); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close: %w", err)
	}
	return c.Quit()
}

// splitRecipients parses a comma-separated "to" config field into trimmed, non-empty addresses.
func splitRecipients(to string) []string {
	parts := strings.Split(to, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// buildEmailMessage renders an RFC 5322 message with an optional MIME attachment. The subject is stripped of
// CR/LF so a title containing newlines can't inject extra headers into the message.
func buildEmailMessage(from string, to []string, subject, body string, attachments ...*Attachment) []byte {
	attachment, body := attachmentForChannel("smtp", body, attachments)
	subject = strings.NewReplacer("\r", " ", "\n", " ").Replace(subject)
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	if attachment != nil {
		boundary := "wiselabz-" + uuid.NewString()
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", boundary)
		fmt.Fprintf(&b, "--%s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary)
		b.WriteString(mimeBase64([]byte(body)))
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s\r\nContent-Disposition: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary,
			mime.FormatMediaType(attachment.ContentType, nil), mime.FormatMediaType("attachment", map[string]string{"filename": attachment.Filename}))
		b.WriteString(mimeBase64(attachment.Data))
		fmt.Fprintf(&b, "--%s--\r\n", boundary)
		return []byte(b.String())
	}
	b.WriteString("Content-Type: text/plain; charset=\"utf-8\"\r\n")
	b.WriteString("\r\n")
	b.WriteString(body)
	b.WriteString("\r\n")
	return []byte(b.String())
}

// testSendTimeout bounds a settings-page test send so a dead endpoint can't hang the request.
const testSendTimeout = 15 * time.Second

// SendTest delivers a short test message through the channel type's real sender using the given
// stored config and decrypted secret. in_app has no external sender and always succeeds. The
// returned error comes from the sender, which never embeds URLs or secrets.
func SendTest(ctx context.Context, channelType string, config map[string]any, secret string) error {
	return defaultSlack.SendTest(ctx, channelType, config, secret)
}

// SendTest delivers a test notification using this sender for Slack API requests.
func (s *SlackSender) SendTest(ctx context.Context, channelType string, config map[string]any, secret string) error {
	if channelType == "in_app" {
		return nil
	}
	sender, ok := channelSenders[channelType]
	if !ok {
		return fmt.Errorf("unsupported channel type %q", channelType)
	}
	ctx, cancel := context.WithTimeout(ctx, testSendTimeout)
	defer cancel()
	if err := sender(ctx, channelCfg{Type: channelType, Enabled: true, Config: config}, secret,
		"WiseLabz test notification", "This is a test message from WiseLabz. If you can read it, this channel is working."); err != nil {
		return err
	}
	if token, _ := config["botToken"].(string); channelType == "slack" && token != "" {
		_, err := s.api(ctx, token, "auth.test", url.Values{})
		return err
	}
	return nil
}

// Conservative limits leave room for the multipart envelope and email base64 overhead.
const discordAttachmentLimit = 8 << 20
const emailAttachmentLimit = 10 << 20
const slackAttachmentLimit = 50 << 20
const webhookAttachmentLimit = 10 << 20

func attachmentLimit(channel string) int {
	switch channel {
	case "smtp":
		return emailAttachmentLimit
	case "discord":
		return discordAttachmentLimit
	case "slack":
		return slackAttachmentLimit
	case "webhook":
		return webhookAttachmentLimit
	default:
		return 0
	}
}

func attachmentForChannel(channel, message string, attachments []*Attachment) (*Attachment, string) {
	if len(attachments) == 0 || attachments[0] == nil {
		return nil, message
	}
	limit := attachmentLimit(channel)
	if limit == 0 {
		return nil, message
	}
	if len(attachments[0].Data) > limit {
		return nil, message + "\n\nLab Book omitted: attachment exceeds this channel's file size limit."
	}
	return attachments[0], message
}
func mimeBase64(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(encoded) > 76 {
		b.WriteString(encoded[:76])
		b.WriteString("\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded)
	b.WriteString("\r\n")
	return b.String()
}
