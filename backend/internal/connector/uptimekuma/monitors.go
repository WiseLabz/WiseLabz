package uptimekuma

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WiseLabz/wiselabz/internal/connector"
	"github.com/WiseLabz/wiselabz/internal/connector/snapshotutil"
)

// Metric names Uptime Kuma exports per monitor.
const (
	metricStatus       = "monitor_status"
	metricCertDays     = "monitor_cert_days_remaining"
	metricCertIsValid  = "monitor_cert_is_valid"
	metricAppVersion   = "app_version"
	defaultHTTPSPort   = 443
	labelMonitorID     = "monitor_id"
	labelMonitorName   = "monitor_name"
	labelMonitorType   = "monitor_type"
	labelMonitorURL    = "monitor_url"
	labelMonitorHost   = "monitor_hostname"
	labelMonitorPort   = "monitor_port"
	monitorKind        = "monitor"
	certificateKind    = "certificate"
	monitorsTitle      = "Monitors"
	certificatesTitle  = "Certificates"
	noMonitorsContent  = "_No active monitors reported. Paused monitors are not exported by Uptime Kuma._"
	noCertificateLabel = "—"
)

// statusNames maps the monitor_status gauge to a name.
var statusNames = map[float64]string{0: "down", 1: "up", 2: "pending", 3: "maintenance"}

// monitor is one Uptime Kuma monitor assembled from its series.
type monitor struct {
	id       string // monitor_id label; empty on versions that do not export it
	name     string
	typ      string
	url      string
	hostname string
	port     int
	status   string
	certDays *float64
	certOK   *bool
}

// key identifies a monitor's series: its id when exported, else every
// identifying label, since names alone may repeat.
func (m monitor) key() string {
	if m.id != "" {
		return "id:" + m.id
	}
	return strings.Join([]string{m.name, m.typ, m.url, m.hostname, strconv.Itoa(m.port)}, "\x00")
}

// target returns the host the monitor checks and its port, if any. A host
// from monitor_hostname wins; URL monitors fall back to the URL's host.
func (m monitor) target() (host string, port int) {
	if m.hostname != "" {
		return strings.ToLower(strings.Trim(m.hostname, "[]")), m.port
	}
	u, err := url.Parse(m.url)
	if err != nil || u.Hostname() == "" {
		return "", 0
	}
	port = m.port
	if p, err := strconv.Atoi(u.Port()); err == nil {
		port = p
	} else if port == 0 && strings.EqualFold(u.Scheme, "https") {
		port = defaultHTTPSPort
	} else if port == 0 && strings.EqualFold(u.Scheme, "http") {
		port = 80
	}
	return strings.ToLower(u.Hostname()), port
}

// labelValue returns a label, treating Uptime Kuma's placeholders for an unset
// field ("null", and the "https://" default URL of non-HTTP monitors) as empty.
func labelValue(labels map[string]string, name string) string {
	v := strings.TrimSpace(labels[name])
	switch strings.ToLower(v) {
	case "null", "undefined", "https://", "http://":
		return ""
	}
	return v
}

// collectMonitors groups the per-monitor series into monitors, in the order
// their first series appeared.
func collectMonitors(samples []sample) []*monitor {
	byKey := map[string]*monitor{}
	var order []*monitor
	for _, s := range samples {
		if s.name != metricStatus && s.name != metricCertDays && s.name != metricCertIsValid {
			continue
		}
		name := labelValue(s.labels, labelMonitorName)
		if name == "" {
			continue
		}
		port, _ := strconv.Atoi(labelValue(s.labels, labelMonitorPort))
		m := monitor{
			id:       labelValue(s.labels, labelMonitorID),
			name:     name,
			typ:      labelValue(s.labels, labelMonitorType),
			url:      labelValue(s.labels, labelMonitorURL),
			hostname: labelValue(s.labels, labelMonitorHost),
			port:     port,
		}
		existing, ok := byKey[m.key()]
		if !ok {
			existing = &m
			byKey[m.key()] = existing
			order = append(order, existing)
		}
		switch s.name {
		case metricStatus:
			existing.status = statusName(s.value)
		case metricCertDays:
			days := s.value
			existing.certDays = &days
		case metricCertIsValid:
			valid := s.value == 1
			existing.certOK = &valid
		}
	}
	return order
}

func statusName(v float64) string {
	if name, ok := statusNames[v]; ok {
		return name
	}
	return "unknown"
}

// buildMonitors renders the monitors section and emits one monitor entity per
// monitor plus one certificate entity per distinct HTTPS endpoint that reports
// certificate data. fetchDay is the UTC start of the fetch day; a
// certificate's not_after is the end of the day that lies the reported number
// of days after it, so its date is right and its time is not.
func buildMonitors(monitors []*monitor, sourceURL string, fetchDay time.Time) (sections []connector.SnapshotSection, entities []connector.SnapshotEntity) {
	if len(monitors) == 0 {
		return []connector.SnapshotSection{{Title: monitorsTitle, Content: noMonitorsContent}}, nil
	}
	nameCount := map[string]int{}
	for _, m := range monitors {
		nameCount[m.name]++
	}
	var b strings.Builder
	b.WriteString("| Monitor | Type | Target | Status | Certificate days left |\n")
	b.WriteString("|---------|------|--------|--------|-----------------------|\n")
	certs := map[string]connector.SnapshotEntity{}
	for _, m := range monitors {
		host, port := m.target()
		targetText := host
		if host != "" && port != 0 {
			targetText = net.JoinHostPort(host, strconv.Itoa(port))
		}
		if m.url != "" && m.hostname == "" {
			targetText = m.url
		}
		certText := noCertificateLabel
		if m.certDays != nil {
			certText = strconv.FormatFloat(*m.certDays, 'f', -1, 64)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", snapshotutil.MDCell(m.name), snapshotutil.MDCell(m.typ),
			snapshotutil.MDCell(targetText), snapshotutil.MDCell(m.status), certText)

		entities = append(entities, monitorEntity(m, host, port, sourceURL, nameCount[m.name] > 1))
		if cert, ok := certificateEntity(m, host, port, fetchDay); ok {
			if _, seen := certs[cert.ExternalID]; !seen {
				certs[cert.ExternalID] = cert
			}
		}
	}
	sections = append(sections, connector.SnapshotSection{Title: monitorsTitle, Content: b.String()})
	if len(certs) > 0 {
		ids := make([]string, 0, len(certs))
		for id := range certs {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		var cb strings.Builder
		cb.WriteString("| Endpoint | Expires | Valid |\n|----------|---------|-------|\n")
		for _, id := range ids {
			cert := certs[id]
			entities = append(entities, cert)
			valid := "—"
			if v, ok := cert.Attributes["valid"].(bool); ok {
				valid = snapshotutil.YesNo(v)
			}
			fmt.Fprintf(&cb, "| %s | %s | %s |\n", snapshotutil.MDCell(id), cert.Attributes["not_after"], valid)
		}
		sections = append(sections, connector.SnapshotSection{Title: certificatesTitle, Content: cb.String()})
	}
	return sections, entities
}

func monitorEntity(m *monitor, host string, port int, sourceURL string, duplicateName bool) connector.SnapshotEntity {
	upstreamID := m.id
	if upstreamID == "" {
		upstreamID = m.name
		if duplicateName {
			sum := sha256.Sum256([]byte(m.key()))
			upstreamID = fmt.Sprintf("%s#%x", m.name, sum[:6])
		}
	}
	attrs := map[string]any{"type": m.typ, "status": m.status}
	if m.url != "" {
		attrs["url"] = m.url
	}
	e := connector.SnapshotEntity{
		Kind:       monitorKind,
		Name:       m.name,
		ExternalID: connector.ScopedExternalID(typeName, sourceURL, upstreamID),
		Attributes: attrs,
	}
	if host != "" {
		attrs["target"] = host
		isIP := net.ParseIP(host) != nil
		attrs["target_is_ip"] = isIP
		if isIP {
			e.IP = host
		} else {
			e.Hostname = host
		}
	}
	if port != 0 {
		attrs["port"] = port
	}
	if m.certDays != nil {
		attrs["cert_days_remaining"] = *m.certDays
	}
	if m.certOK != nil {
		attrs["cert_valid"] = *m.certOK
	}
	return e
}

func certificateEntity(m *monitor, host string, port int, fetchDay time.Time) (connector.SnapshotEntity, bool) {
	if m.certDays == nil || host == "" {
		return connector.SnapshotEntity{}, false
	}
	if port == 0 {
		port = defaultHTTPSPort
	}
	id := net.JoinHostPort(host, strconv.Itoa(port))
	// The last second of the day the certificate expires on: days left
	// computed from it on the sync day equals Uptime Kuma's own count.
	notAfter := fetchDay.AddDate(0, 0, int(*m.certDays)+1).Add(-time.Second).UTC().Format(time.RFC3339)
	attrs := map[string]any{"host": host, "port": port, "not_after": notAfter}
	if m.certOK != nil {
		attrs["valid"] = *m.certOK
	}
	e := connector.SnapshotEntity{Kind: certificateKind, Name: id, ExternalID: id, Attributes: attrs}
	if net.ParseIP(host) != nil {
		e.IP = host
	} else {
		e.Hostname = host
	}
	return e, true
}

// appVersion returns the version from the app_version series, if exported.
func appVersion(samples []sample) string {
	for _, s := range samples {
		if s.name == metricAppVersion {
			return s.labels["version"]
		}
	}
	return ""
}
