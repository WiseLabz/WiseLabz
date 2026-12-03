// Package notifications provides notification dispatching (in-app, SMTP, webhook, Discord, Slack,
// ntfy, Telegram, Gotify, Pushover, Matrix, Apprise) with per-channel delivery tracking and bounded retry for failed deliveries.
package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/WiseLabz/wiselabz/internal/blobstore"
	"github.com/WiseLabz/wiselabz/internal/crypto"
	"github.com/WiseLabz/wiselabz/internal/logsafe"
	"github.com/WiseLabz/wiselabz/internal/store"
	"github.com/WiseLabz/wiselabz/internal/ws"
)

// retrySchedule is the backoff delay before each retry attempt (index 0 = delay before the
// 2nd attempt, etc).
// ponytail: fixed schedule, not exponential-from-config; add jitter/config if a real deployment needs it.
var retrySchedule = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}

// maxDeliveryAttempts caps retries; once exhausted a failed delivery stays failed with no next_attempt_at.
const maxDeliveryAttempts = 5 // len(retrySchedule)

const maxConcurrentNotifications = 8

// Dispatcher routes alert events to notification channels based on config.
type Dispatcher struct {
	store     *store.Store
	hub       *ws.Hub
	blobs     *blobstore.Store
	slack     *SlackSender
	fanoutSem chan struct{}
	encKey    []byte // decodes per-channel signing secrets; nil disables signing
	// inflight tracks every goroutine spawned by the Notify* entry points. Nothing in
	// production waits on it today; it exists so callers (today: tests) can wait for real
	// quiescence instead of guessing at a sleep, and so a future graceful shutdown can drain.
	inflight sync.WaitGroup
}

// NewDispatcher creates a new notification dispatcher.
func NewDispatcher(s *store.Store, hub *ws.Hub) *Dispatcher {
	return &Dispatcher{store: s, hub: hub, slack: defaultSlack, fanoutSem: make(chan struct{}, maxConcurrentNotifications)}
}

// SetSlackSender configures the Slack API sender before dispatch begins.
func (d *Dispatcher) SetSlackSender(sender *SlackSender) { d.slack = sender }

// Wait blocks until every in-flight goroutine spawned by the Notify* entry
// points has finished. Graceful shutdown calls this after the scheduler has
// stopped so the DB isn't closed out from under a still-running dispatch.
func (d *Dispatcher) Wait() {
	d.inflight.Wait()
}

// SetEncryptionKey installs the base64 key used to decrypt per-channel webhook signing
// secrets. An invalid key leaves signing disabled and is logged.
func (d *Dispatcher) SetEncryptionKey(b64 string) {
	key, err := crypto.DecodeKey(b64)
	if err != nil {
		slog.Error("notification signing disabled: invalid encryption key", "error", err)
		return
	}
	d.encKey = key
}

// SetBlobStore enables persistence of report attachments for delivery retries.
func (d *Dispatcher) SetBlobStore(blobs *blobstore.Store) { d.blobs = blobs }

// maxNotifyUsers bounds the single-page user fetch in NotifyAlertCreated.
// ponytail: fine for a self-hosted ops tool's user count; paginate if that changes.
const maxNotifyUsers = 1000

// connectorAudience narrows users to those holding a grant on connectorID so a
// notification's title/description never reaches someone who can't view the
// connector (#527). An empty connectorID is not connector-scoped and keeps
// every user; a lookup failure fails closed (no recipients).
func (d *Dispatcher) connectorAudience(ctx context.Context, users []store.User, connectorID string) []store.User {
	if connectorID == "" {
		return users
	}
	ids, err := d.store.ConnectorReaderIDs(ctx, connectorID)
	if err != nil {
		slog.Error("failed to resolve connector audience for notification", "error", err, "connectorID", logsafe.Sanitize(connectorID))
		return nil
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	out := make([]store.User, 0, len(ids))
	for _, u := range users {
		if allowed[u.ID] {
			out = append(out, u)
		}
	}
	return out
}

// NotifyAlertCreated dispatches a newly created alert to every active user
// who can view the alert's connector.
func (d *Dispatcher) NotifyAlertCreated(ctx context.Context, alertID, title, message string) {
	users, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for alert notification", "error", err)
		return
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	severity := ""
	connectorID := ""
	if alertID != "" {
		if alert, err := d.store.GetAlert(ctx, alertID); err != nil {
			slog.Error("failed to fetch alert for notification", "error", err, "alertID", alertID)
		} else {
			severity = alert.Severity
			connectorID = alert.ServiceID
		}
	}
	users = d.connectorAudience(ctx, users, connectorID)
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.notifyAlertCreated(users, channels, routes, alertID, severity, connectorID, title, message)
	}()
}

// NotifyAlertsCreated reuses users, channels, and routing for a committed sync batch.
// Alert metadata is supplied by the caller, avoiding a lookup for every alert.
func (d *Dispatcher) NotifyAlertsCreated(ctx context.Context, alerts []store.AlertRecord) {
	if len(alerts) == 0 {
		return
	}
	users, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for alert notifications", "error", err)
		return
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	batch := append([]store.AlertRecord(nil), alerts...)
	audiences := map[string][]store.User{}
	for _, alert := range batch {
		if _, ok := audiences[alert.ServiceID]; !ok {
			audiences[alert.ServiceID] = d.connectorAudience(ctx, users, alert.ServiceID)
		}
	}
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		for _, alert := range batch {
			d.notifyAlertCreated(audiences[alert.ServiceID], channels, routes, alert.ID, alert.Severity, alert.ServiceID, alert.Title, alert.Description)
		}
	}()
}

func (d *Dispatcher) notifyAlertCreated(users []store.User, channels []channelCfg, routes []routeCfg, alertID, severity, connectorID, title, message string) {
	d.fanOut(users, channels, routes, alertID, "alert.created", severity, connectorID, title, message)
}

// NotifyFindingCreated dispatches a quality finding notification (a newly
// opened finding, or one whose severity just escalated — the caller, quality
// Checker, decides when that's the case) to every active user, generic
// across every finding check_type.
func (d *Dispatcher) NotifyFindingCreated(ctx context.Context, findingID, title, message string) {
	users, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for finding notification", "error", err, "findingID", findingID)
		return
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	severity := ""
	connectorID := ""
	if findingID != "" {
		if finding, err := d.store.GetQualityFinding(ctx, findingID); err != nil {
			slog.Error("failed to fetch finding for notification", "error", err, "findingID", findingID)
		} else {
			severity = finding.Severity
			connectorID = finding.ConnectorID
		}
	}
	users = d.connectorAudience(ctx, users, connectorID)
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.notifyFindingCreated(users, channels, routes, severity, connectorID, title, message)
	}()
}

// notifyFindingCreated fans out like notifyAlertCreated. It reuses notifyAlert
// with an empty alertID: a finding isn't an alert, and ponytail: the in-app
// notification/WS payload has no finding deep-link yet — add one (a real
// findingId column) if the UI needs to navigate straight to it.
func (d *Dispatcher) notifyFindingCreated(users []store.User, channels []channelCfg, routes []routeCfg, severity, connectorID, title, message string) {
	d.fanOut(users, channels, routes, "", "finding.created", severity, connectorID, title, message)
}

// EventSystemJobFailed is sent when a scheduled background job starts failing
// (severity "warning") and again when it recovers (severity "info").
const EventSystemJobFailed = "system.job_failed"

// NotifySystemEvent dispatches a system-level event (not tied to an alert,
// finding or connector, e.g. EventSystemJobFailed) to every active user,
// fanning out like NotifyFindingCreated and honouring per-event routing.
func (d *Dispatcher) NotifySystemEvent(ctx context.Context, eventType, severity, title, message string) {
	users, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for system notification", "error", err, "eventType", eventType)
		return
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.fanOut(users, channels, routes, "", eventType, severity, "", title, message)
	}()
}

// Runbook run events (see internal/runbookrun). A run that succeeds or is
// cancelled sends nothing.
const (
	// EventRunbookRunFailed is sent when a runbook run becomes failed: a step
	// failed or timed out, a grant was revoked, or a restart interrupted it.
	EventRunbookRunFailed = "runbook.run_failed"
	// EventRunbookRunWaiting is sent when a runbook run pauses on a manual
	// step and waits for a user to confirm it.
	EventRunbookRunWaiting = "runbook.run_waiting"
	// EventRunbookRunApprovalRequested is sent to eligible approvers when a
	// runbook run is waiting for a second operator's approval.
	EventRunbookRunApprovalRequested = "runbook.run_approval_requested"
)

// NotifyUsers dispatches a notification only to the listed active users.
// fanOut still sends configured external channels once for the recipient set.
func (d *Dispatcher) NotifyUsers(ctx context.Context, userIDs []string, eventType, severity, title, message string) {
	if len(userIDs) == 0 {
		return
	}
	wanted := make(map[string]struct{}, len(userIDs))
	for _, id := range userIDs {
		wanted[id] = struct{}{}
	}
	users := make([]store.User, 0, len(wanted))
	for offset := 0; len(wanted) > 0; {
		page, total, err := d.store.ListUsers(ctx, offset, maxNotifyUsers)
		if err != nil {
			slog.Error("failed to list users for targeted notification", "error", err, "eventType", eventType)
			return
		}
		for _, user := range page {
			if _, ok := wanted[user.ID]; ok {
				users = append(users, user)
				delete(wanted, user.ID)
			}
		}
		if len(page) == 0 || offset+len(page) >= total {
			break
		}
		// Continue from the end of the page so targeted recipients beyond the
		// first user page are still reached.
		offset += len(page)
	}
	if len(users) == 0 {
		return
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.fanOut(users, channels, routes, "", eventType, severity, "", title, message)
	}()
}

// NotifyRunbookRun dispatches a runbook run event, honouring per-event routing
// like NotifySystemEvent. connectorID is the connector of the step the event
// is about: when set, only users holding a grant on it are notified, because
// the message names that step. An empty connectorID (a manual step) reaches
// every active user. A non-empty actorID adds that user to the audience even
// without a grant on connectorID, so a run's owner still hears about their own
// run after a revoked grant; callers pass it only for events about that user's
// run. The actor is resolved from the same user list (a deleted user is absent,
// a disabled one is skipped by fanOut) and is never notified twice.
func (d *Dispatcher) NotifyRunbookRun(ctx context.Context, eventType, severity, connectorID, actorID, title, message string) {
	all, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for runbook run notification", "error", err, "eventType", eventType)
		return
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	users := d.connectorAudience(ctx, all, connectorID)
	if actorID != "" && !slices.ContainsFunc(users, func(u store.User) bool { return u.ID == actorID }) {
		if i := slices.IndexFunc(all, func(u store.User) bool { return u.ID == actorID }); i >= 0 {
			users = append(users, all[i])
		}
	}
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.fanOut(users, channels, routes, "", eventType, severity, connectorID, title, message)
	}()
}

// NotifyAdmins dispatches a system-level event like NotifySystemEvent, but only
// to instance admins: for problems only an admin can fix and whose details
// other users have no grant to see (e.g. connectors declared in config.yaml).
func (d *Dispatcher) NotifyAdmins(ctx context.Context, eventType, severity, title, message string) {
	users, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for admin notification", "error", err, "eventType", eventType)
		return
	}
	admins := users[:0]
	for _, u := range users {
		if u.InstanceAdminRole == "admin" {
			admins = append(admins, u)
		}
	}
	channels := d.loadChannels(ctx)
	routes := d.loadRouting(ctx)
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.fanOut(admins, channels, routes, "", eventType, severity, "", title, message)
	}()
}

// NotifyReport delivers a generated report to every active user's in-app
// inbox and directly to the enabled channel types selected by its definition.
// Report delivery intentionally bypasses notification routing rules.
func (d *Dispatcher) NotifyReport(ctx context.Context, title, message string, selected []string, attachments ...*Attachment) {
	users, _, err := d.store.ListUsers(ctx, 0, maxNotifyUsers)
	if err != nil {
		slog.Error("failed to list users for report notification", "error", err)
		return
	}
	channels := d.loadChannels(ctx)
	want := map[string]bool{}
	for _, typ := range selected {
		if typ == "email" {
			typ = "smtp"
		}
		want[typ] = true
	}
	var selectedChannels []channelCfg
	for _, cfg := range channels {
		if want[cfg.Type] {
			selectedChannels = append(selectedChannels, cfg)
		}
	}
	d.inflight.Add(1)
	go func() {
		defer d.inflight.Done()
		d.fanOut(users, selectedChannels, nil, "", "report.generated", "", "", title, message, attachments...)
	}()
}

// fanOut keeps in-app notifications per user and sends global channels once,
// using one immediate recipient's notification row for delivery tracking/retries.
func (d *Dispatcher) fanOut(users []store.User, channels []channelCfg, routes []routeCfg, alertID, eventType, severity, connectorID, title, message string, attachments ...*Attachment) {
	externalIDs := make(chan string, len(users))
	var pending sync.WaitGroup
	for _, u := range users {
		if u.Disabled {
			continue
		}
		d.fanoutSem <- struct{}{}
		pending.Add(1)
		go func(user store.User) {
			defer pending.Done()
			defer func() { <-d.fanoutSem }()
			id, ok := d.sendInApp(context.Background(), user.ID, alertID, eventType, title, message)
			if ok && (user.DigestCadence == "off" || eventType == "report.generated") {
				externalIDs <- id
			}
		}(u)
	}
	pending.Wait()
	close(externalIDs)
	if id, ok := <-externalIDs; ok {
		d.notifyExternalChannels(context.Background(), id, channels, routes, eventType, severity, connectorID, "", title, message, attachments...)
	}
}

// channelCfg is one entry of the notification_config "channels" array.
type channelCfg struct {
	Type     string         `json:"type"`
	Enabled  bool           `json:"enabled"`
	Config   map[string]any `json:"config"`
	BotToken string         `json:"-"`
}

// routeCfg is one entry of the notification_config "routing" array.
type routeCfg struct {
	EventType         string `json:"eventType"`
	Channel           string `json:"channel"`
	Enabled           bool   `json:"enabled"`
	MinSeverity       string `json:"minSeverity"`
	ConnectorCategory string `json:"connectorCategory"`
	ConnectorID       string `json:"connectorId"`
}

// loadChannels reads the configured notification channels. Returns nil (no channels) on any
// read/parse error so callers just skip optional channels — in-app delivery never depends on this.
func (d *Dispatcher) loadChannels(ctx context.Context) []channelCfg {
	var raw string
	if err := d.store.DB().QueryRowContext(ctx, `SELECT config_json FROM notification_config WHERE id = 1`).Scan(&raw); err != nil || raw == "" {
		return nil
	}
	var doc struct {
		Channels []channelCfg `json:"channels"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil
	}
	return doc.Channels
}

// loadRouting reads the configured notification routing rules. Returns nil on any
// read/parse error so callers just skip optional routing gates — in-app delivery never depends on this.
func (d *Dispatcher) loadRouting(ctx context.Context) []routeCfg {
	var raw string
	if err := d.store.DB().QueryRowContext(ctx, `SELECT config_json FROM notification_config WHERE id = 1`).Scan(&raw); err != nil || raw == "" {
		return nil
	}
	var doc struct {
		Routing []routeCfg `json:"routing"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil
	}
	return doc.Routing
}

// channel returns the config for the given channel type and whether it's enabled.
func (d *Dispatcher) channel(ctx context.Context, typ string) (channelCfg, bool) {
	for _, c := range d.loadChannels(ctx) {
		if c.Type == typ {
			return c, c.Enabled
		}
	}
	return channelCfg{}, false
}

// NotifyAlert dispatches an alert to all configured channels, recording a delivery row per
// channel attempted (see store.DeliveryRecord).
func (d *Dispatcher) NotifyAlert(alertID, userID, eventType, title, message string) {
	ctx := context.Background()
	d.notifyAlert(ctx, d.loadChannels(ctx), d.loadRouting(ctx), alertID, userID, eventType, "", "", title, message, false)
}

func (d *Dispatcher) notifyAlert(ctx context.Context, channels []channelCfg, routes []routeCfg, alertID, userID, eventType, severity, connectorID, title, message string, skipExternal bool) {
	notifID, ok := d.sendInApp(ctx, userID, alertID, eventType, title, message)
	if !ok {
		return
	}
	if skipExternal {
		return
	}
	d.notifyExternalChannels(ctx, notifID, channels, routes, eventType, severity, connectorID, userID, title, message)
}

func (d *Dispatcher) sendInApp(ctx context.Context, userID, alertID, eventType, title, message string) (string, bool) {
	notifID, err := d.createInApp(ctx, userID, alertID, eventType, title, message)
	if err != nil {
		slog.Error("failed to create in-app notification", "error", err)
		return "", false
	}
	d.recordDelivery(ctx, notifID, "in_app", store.DeliveryStatusSent, "")
	if d.hub != nil {
		d.hub.BroadcastToUser(userID, eventType, map[string]any{
			"alertId": alertID,
			"title":   title,
			"message": message,
		})
	}
	return notifID, true
}

// externalChannelTypes lists every channel type notifyExternalChannels attempts, in delivery
// order. Each must have an entry in channelSenders (see channels.go).
var externalChannelTypes = []string{"smtp", "webhook", "discord", "slack", "ntfy", "telegram", "gotify", "pushover", "matrix", "apprise"}

func (d *Dispatcher) notifyExternalChannels(ctx context.Context, notifID string, channels []channelCfg, routes []routeCfg, eventType, severity, connectorID, _, title, message string, attachments ...*Attachment) {
	connectorCategory := d.notificationConnectorCategory(ctx, connectorID)
	shouldSkip := func(channel string) bool {
		return shouldSkipRoute(routes, eventType, channel, severity, connectorCategory, connectorID)
	}
	for _, channelType := range externalChannelTypes {
		if shouldSkip(channelType) {
			continue
		}
		if cfg, enabled := findChannel(channels, channelType); enabled {
			d.attemptChannel(ctx, notifID, channelType, cfg, title, message, attachments...)
		}
	}
}

func (d *Dispatcher) notificationConnectorCategory(ctx context.Context, connectorID string) string {
	if connectorID != "" {
		if connector, err := d.store.GetConnector(ctx, connectorID); err != nil {
			slog.Error("failed to fetch connector for notification", "error", err, "connectorID", logsafe.Sanitize(connectorID))
			// Treat as unknown category; routes with a category filter just won't match.
		} else {
			return connector.Category
		}
	}
	return ""
}

func shouldSkipRoute(routes []routeCfg, eventType, channel, severity, connectorCategory, connectorID string) bool {
	if len(routes) == 0 {
		// No routing configured; proceed with normal channel-based delivery.
		return false
	}
	route, foundRoute := findRoute(routes, eventType, channel)
	if !foundRoute || !route.Enabled || severityRank(severity) > severityRank(route.MinSeverity) {
		return true
	}
	return (route.ConnectorCategory != "" && route.ConnectorCategory != connectorCategory) ||
		(route.ConnectorID != "" && route.ConnectorID != connectorID)
}

func findChannel(channels []channelCfg, typ string) (channelCfg, bool) {
	for _, c := range channels {
		if c.Type == typ {
			return c, c.Enabled
		}
	}
	return channelCfg{}, false
}

// findRoute returns the first routing rule matching both eventType and channel, and whether one was found.
func findRoute(routes []routeCfg, eventType, channel string) (routeCfg, bool) {
	for _, r := range routes {
		if r.EventType == eventType && r.Channel == channel {
			return r, true
		}
	}
	return routeCfg{}, false
}

// severityRank returns a numeric rank for routing: critical=0, warning=1, info=2, unknown=3.
// Lower rank = more severe. This must match the severity hierarchy elsewhere in the codebase.
func severityRank(severity string) int {
	switch severity {
	case "critical":
		return 0
	case "warning":
		return 1
	case "info":
		return 2
	default:
		return 3
	}
}

// createInApp creates the in-app notification row and returns its ID.
func (d *Dispatcher) createInApp(ctx context.Context, userID, alertID, eventType, title, message string) (string, error) {
	n := &store.NotificationRecord{
		UserID:    userID,
		AlertID:   alertID,
		EventType: eventType,
		Title:     title,
		Message:   message,
	}
	if err := d.store.CreateNotification(ctx, n); err != nil {
		return "", err
	}
	return n.ID, nil
}

// recordDelivery persists the outcome of a first delivery attempt for one channel.
func (d *Dispatcher) recordDelivery(ctx context.Context, notificationID, channel string, status store.DeliveryStatus, lastError string) {
	rec := &store.DeliveryRecord{
		NotificationID: notificationID,
		Channel:        channel,
		Status:         status,
		Attempts:       1,
		LastError:      lastError,
	}
	if status == store.DeliveryStatusFailed {
		rec.NextAttemptAt = time.Now().UTC().Add(retrySchedule[0]).Format(time.RFC3339)
	}
	if err := d.store.CreateDelivery(ctx, rec); err != nil {
		slog.Error("record delivery", "error", err, "channel", channel)
	}
}

// attemptChannel sends title/message to the given channel type using its channelSenders entry
// and records the resulting delivery status under channelType.
func (d *Dispatcher) attemptChannel(ctx context.Context, notificationID, channelType string, cfg channelCfg, title, message string, attachments ...*Attachment) {
	sender, ok := channelSenders[channelType]
	if channelType == "slack" {
		sender = d.slack.sendChannel
	}
	if !ok {
		d.recordDelivery(ctx, notificationID, channelType, store.DeliveryStatusFailed, "unsupported channel type")
		return
	}
	cfg.BotToken = d.botToken(cfg)
	if err := sender(ctx, cfg, d.signingSecret(cfg), title, message, attachments...); err != nil {
		// Persist before recording the failure so the retrier cannot run ahead and find no file.
		if len(attachments) > 0 && attachments[0] != nil && attachmentLimit(channelType) > 0 && len(attachments[0].Data) <= attachmentLimit(channelType) && canRetryFile(channelType, cfg) {
			d.persistNotificationFile(ctx, notificationID, attachments[0])
		}
		d.recordDelivery(ctx, notificationID, channelType, store.DeliveryStatusFailed, err.Error())
		return
	}
	d.recordDelivery(ctx, notificationID, channelType, store.DeliveryStatusSent, "")
}

// canRetryFile reports whether a retry of this channel can carry the Lab Book file. Slack uploads
// need both a bot token and a channel ID, so a Slack retry without them would send text only.
func canRetryFile(channelType string, cfg channelCfg) bool {
	channelID, _ := cfg.Config["channelId"].(string)
	return channelType != "slack" || (cfg.BotToken != "" && channelID != "")
}

func (d *Dispatcher) persistNotificationFile(ctx context.Context, notificationID string, attachment *Attachment) {
	if d.blobs == nil {
		return
	}
	blobstore.PublicationMu.Lock()
	defer blobstore.PublicationMu.Unlock()
	if _, err := d.store.GetNotificationFile(ctx, notificationID); err == nil {
		return
	}
	blob, err := d.blobs.PutGenerated(bytes.NewReader(attachment.Data), attachment.ContentType)
	if err != nil {
		slog.Warn("persist notification attachment", "error", err, "notificationId", notificationID)
		return
	}
	if err := d.store.PutNotificationFile(ctx, &store.NotificationFile{
		NotificationID: notificationID,
		Filename:       attachment.Filename,
		ContentType:    attachment.ContentType,
		SHA256:         blob.SHA256,
		Size:           blob.Size,
	}); err != nil {
		slog.Warn("record notification attachment", "error", err, "notificationId", notificationID)
	}
}

// retryAttachment loads the retained file for a notification. A missing row means there was no file
// to retain, while any other lookup error is returned so the delivery is rescheduled.
func (d *Dispatcher) retryAttachment(ctx context.Context, notificationID string) (*Attachment, string, error) {
	file, err := d.store.GetNotificationFile(ctx, notificationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if d.blobs != nil {
		f, err := d.blobs.Open(file.SHA256)
		if err == nil {
			defer f.Close() //nolint:errcheck
			data, readErr := io.ReadAll(io.LimitReader(f, (50<<20)+1))
			if readErr == nil && int64(len(data)) == file.Size && len(data) <= 50<<20 {
				sum := sha256.Sum256(data)
				if hex.EncodeToString(sum[:]) == file.SHA256 {
					return &Attachment{Filename: file.Filename, ContentType: file.ContentType, Data: data}, "", nil
				}
			}
		}
	}
	return nil, "Lab Book omitted: file no longer available.", nil
}
