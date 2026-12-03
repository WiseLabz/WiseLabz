// Package uptimekuma implements a read-only Uptime Kuma connector. It reads the
// Prometheus /metrics endpoint with an API key and reports each active monitor,
// plus the TLS certificates Uptime Kuma tracks for HTTPS monitors.
package uptimekuma

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/WiseLabz/wiselabz/internal/connector"
)

const (
	typeName    = "uptimekuma"
	displayName = "Uptime Kuma"
	category    = "monitoring"
	metricsPath = "/metrics"
)

// attributeCatalog declares the Attributes this connector fills, exposed via
// GET /api/compliance/schema.
var attributeCatalog = map[string][]connector.AttributeSpec{
	monitorKind: {
		{Name: "type", Type: "string", Description: "Monitor type (http, keyword, ping, port, dns, docker, push, group, ...)"},
		{Name: "status", Type: "string", Description: "Last reported status: up, down, pending, maintenance or unknown"},
		{Name: "url", Type: "string", Description: "Monitored URL, for URL-based monitors"},
		{Name: "target", Type: "string", Description: "Host name or IP address the monitor checks, lowercased"},
		{Name: "target_is_ip", Type: "boolean", Description: "Whether the target is an IP address rather than a host name"},
		{Name: "port", Type: "number", Description: "Port the monitor checks, when known"},
		{Name: "cert_days_remaining", Type: "number", Description: "Days until the monitored TLS certificate expires, as reported by Uptime Kuma"},
		{Name: "cert_valid", Type: "boolean", Description: "Whether Uptime Kuma considers the monitored TLS certificate valid"},
	},
	certificateKind: {
		{Name: "host", Type: "string", Description: "Host name or IP address of the HTTPS endpoint"},
		{Name: "port", Type: "number", Description: "TCP port of the HTTPS endpoint"},
		{Name: "not_after", Type: "string", Description: "Certificate expiry as a UTC timestamp (RFC 3339), derived from Uptime Kuma's days-remaining count: the last second of the expiry day"},
		{Name: "valid", Type: "boolean", Description: "Whether Uptime Kuma considers the certificate valid"},
	},
}

func init() {
	connector.Register(connector.TypeSchema{
		Type:      typeName,
		Category:  category,
		Name:      displayName,
		Discovery: discovery,
		Fields: []connector.SchemaField{
			{Key: "url", Label: "Uptime Kuma URL", Type: "text", Required: true, Placeholder: "http://uptime-kuma.example.com:3001", Description: "Base URL of the Uptime Kuma web interface. Only GET /metrics is requested."},
			{Key: "api_key", Label: "API Key", Type: "password", Required: false, Description: "Create one under Settings → API Keys. Leave empty only when Uptime Kuma runs with authentication disabled."},
			{Key: "verify_tls", Label: "Verify TLS", Type: "toggle", Required: false, Default: "true"},
		},
	}, newConnector)
	connector.RegisterAttributeCatalog(typeName, attributeCatalog)
}

// Connector reads monitors from an Uptime Kuma instance.
type Connector struct {
	url    string
	apiKey string
	client *http.Client
	now    func() time.Time
}

func newConnector(config map[string]any) (connector.Connector, error) {
	rawURL, _ := config["url"].(string)
	apiKey, _ := config["api_key"].(string)
	verifyTLS := true
	if v, ok := config["verify_tls"].(bool); ok {
		verifyTLS = v
	}
	return &Connector{
		url:    strings.TrimSuffix(strings.TrimSpace(rawURL), "/"),
		apiKey: strings.TrimSpace(apiKey),
		client: connector.NewHTTPClient(connector.HTTPClientOptions{SkipTLSVerify: !verifyTLS}),
		now:    time.Now,
	}, nil
}

// Name returns the connector display name.
func (c *Connector) Name() string { return displayName }

// Type returns the connector type identifier.
func (c *Connector) Type() string { return typeName }

// Category returns the connector category.
func (c *Connector) Category() string { return category }

// Validate checks that /metrics answers with Uptime Kuma metrics.
func (c *Connector) Validate(ctx context.Context, _ map[string]any) error {
	_, err := c.readMetrics(ctx)
	return err
}

// Fetch reads /metrics and reports monitors and certificates.
func (c *Connector) Fetch(ctx context.Context, _ map[string]any) (snapshot *connector.ServiceSnapshot, fetchErr error) {
	defer func() { snapshot, fetchErr = connector.FinalizeSnapshot(snapshot, fetchErr) }()
	start := c.now()
	exp, err := c.readMetrics(ctx)
	if err != nil {
		return nil, err
	}
	fetchDay := start.UTC().Truncate(24 * time.Hour)
	sections, entities := buildMonitors(collectMonitors(exp.samples), c.url, fetchDay)
	metadata := map[string]string{"uptimekuma_url": c.url}
	if v := appVersion(exp.samples); v != "" {
		metadata["uptimekuma_version"] = v
	}
	return &connector.ServiceSnapshot{
		ServiceName: displayName,
		Type:        typeName,
		Sections:    sections,
		Entities:    entities,
		Metadata:    metadata,
		FetchedAt:   start,
	}, nil
}

// readMetrics requests and parses /metrics. A body that is not a Prometheus
// exposition, or one without Uptime Kuma's monitor_status family, is reported
// as a malformed response: the URL most likely points at something else.
func (c *Connector) readMetrics(ctx context.Context) (exposition, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+metricsPath, nil)
	if err != nil {
		return exposition{}, err
	}
	req.Header.Set("Accept", "text/plain")
	if c.apiKey != "" {
		// Uptime Kuma reads the API key from the basic auth password and
		// ignores the user name.
		req.SetBasicAuth("", c.apiKey)
	}
	data, err := connector.Do(c.client, req)
	if err != nil {
		return exposition{}, err
	}
	exp, err := parseExposition(data)
	if err != nil {
		return exposition{}, connector.NewMalformedResponseError(err)
	}
	if !exp.typed[metricStatus] && !hasSample(exp.samples, metricStatus) {
		return exposition{}, connector.NewMalformedResponseError(errors.New("no " + metricStatus + " metric: not an Uptime Kuma /metrics endpoint"))
	}
	return exp, nil
}

func hasSample(samples []sample, name string) bool {
	for _, s := range samples {
		if s.name == name {
			return true
		}
	}
	return false
}
