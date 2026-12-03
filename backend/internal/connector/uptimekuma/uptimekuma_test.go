package uptimekuma

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/WiseLabz/wiselabz/internal/compliance"
	"github.com/WiseLabz/wiselabz/internal/connector"
)

func newTestConnector(t *testing.T, body string, wantKey string) *Connector {
	t.Helper()
	connector.AllowLoopbackForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		if _, key, _ := r.BasicAuth(); key != wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := newConnector(map[string]any{"url": srv.URL + "/", "api_key": "uk1_test"})
	if err != nil {
		t.Fatal(err)
	}
	conn := c.(*Connector)
	conn.now = func() time.Time { return time.Date(2026, 12, 3, 15, 4, 5, 0, time.UTC) }
	return conn
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func entitiesByName(snapshot *connector.ServiceSnapshot, kind string) map[string][]connector.SnapshotEntity {
	out := map[string][]connector.SnapshotEntity{}
	for _, e := range snapshot.Entities {
		if e.Kind == kind {
			out[e.Name] = append(out[e.Name], e)
		}
	}
	return out
}

func TestFetchV1(t *testing.T) {
	c := newTestConnector(t, fixture(t, "metrics_v1.txt"), "uk1_test")
	if err := c.Validate(context.Background(), nil); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	snapshot, err := c.Fetch(context.Background(), nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := snapshot.Metadata["uptimekuma_version"]; got != "1.23.16" {
		t.Errorf("version metadata = %q", got)
	}
	monitors := entitiesByName(snapshot, monitorKind)
	if len(monitors) != 7 {
		t.Fatalf("monitor names = %d (%v), want 7", len(monitors), monitors)
	}

	wiki := monitors["Wiki"][0]
	if wiki.Hostname != "wiki.example.lan" || wiki.IP != "" {
		t.Errorf("Wiki host = %q ip = %q", wiki.Hostname, wiki.IP)
	}
	if wiki.Attributes["status"] != "up" || wiki.Attributes["port"] != 443 || wiki.Attributes["cert_days_remaining"] != 42.0 || wiki.Attributes["cert_valid"] != true {
		t.Errorf("Wiki attributes = %v", wiki.Attributes)
	}
	if _, ok := wiki.Attributes["response_time"]; ok {
		t.Error("response_time must not be an attribute: it changes every sync")
	}

	nas := monitors["NAS ping"][0]
	if nas.IP != "192.0.2.10" || nas.Hostname != "" || nas.Attributes["target_is_ip"] != true {
		t.Errorf("NAS ping = %+v", nas)
	}
	if _, ok := nas.Attributes["url"]; ok {
		t.Error("the https:// placeholder URL must be dropped")
	}
	db := monitors[`DB "primary" port`][0]
	if db.Hostname != "db.example.lan" || db.Attributes["port"] != 5432 || db.Attributes["status"] != "pending" {
		t.Errorf("DB monitor = %+v", db)
	}
	router := monitors["Router"][0]
	if router.IP != "2001:db8::1" || router.Attributes["status"] != "maintenance" {
		t.Errorf("Router = %+v", router)
	}

	backups := monitors["Backups"]
	if len(backups) != 2 || backups[0].ExternalID == backups[1].ExternalID {
		t.Fatalf("duplicate-name monitors must get distinct external IDs: %+v", backups)
	}
	if backups[0].Hostname != "" || backups[0].IP != "" {
		t.Errorf("push monitor has a target: %+v", backups[0])
	}

	certs := entitiesByName(snapshot, certificateKind)
	if len(certs) != 2 {
		t.Fatalf("certificates = %v, want wiki and legacy deduplicated", certs)
	}
	wikiCert := certs["wiki.example.lan:443"][0]
	if wikiCert.Attributes["not_after"] != "2027-01-14T23:59:59Z" || wikiCert.Attributes["valid"] != true {
		t.Errorf("wiki certificate = %v", wikiCert.Attributes)
	}
	legacy := certs["legacy.example.lan:8443"][0]
	if legacy.Attributes["not_after"] != "2026-11-30T23:59:59Z" || legacy.Attributes["valid"] != false {
		t.Errorf("legacy certificate = %v", legacy.Attributes)
	}
	if len(snapshot.Sections) != 2 {
		t.Errorf("sections = %d, want monitors and certificates", len(snapshot.Sections))
	}
}

func TestExternalIDsIgnoreSeriesOrder(t *testing.T) {
	exp, err := parseExposition([]byte(fixture(t, "metrics_v1.txt")))
	if err != nil {
		t.Fatal(err)
	}
	ids := func(samples []sample) map[string]bool {
		_, entities := buildMonitors(collectMonitors(samples), "http://kuma.example.lan", time.Time{})
		out := map[string]bool{}
		for _, e := range entities {
			out[e.Kind+"/"+e.ExternalID] = true
		}
		return out
	}
	reversed := slices.Clone(exp.samples)
	slices.Reverse(reversed)
	if a, b := ids(exp.samples), ids(reversed); !maps.Equal(a, b) {
		t.Fatalf("external IDs depend on series order:\n%v\n%v", a, b)
	}
}

func TestFetchMonitorID(t *testing.T) {
	body := "# TYPE monitor_status gauge\n" +
		`monitor_status{monitor_id="7",monitor_name="Wiki",monitor_type="http",monitor_url="https://wiki.example.lan",monitor_hostname="",monitor_port=""} 1` + "\n" +
		`monitor_status{monitor_id="8",monitor_name="Wiki",monitor_type="http",monitor_url="https://wiki2.example.lan",monitor_hostname="",monitor_port=""} 1` + "\n"
	c := newTestConnector(t, body, "uk1_test")
	snapshot, err := c.Fetch(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entities) != 2 {
		t.Fatalf("entities = %+v", snapshot.Entities)
	}
	if want := connector.ScopedExternalID(typeName, c.url, "7"); snapshot.Entities[0].ExternalID != want {
		t.Errorf("ExternalID = %q, want %q", snapshot.Entities[0].ExternalID, want)
	}
}

func TestFetchNoMonitors(t *testing.T) {
	c := newTestConnector(t, "# HELP monitor_status x\n# TYPE monitor_status gauge\nprocess_cpu_user_seconds_total 1\n", "uk1_test")
	snapshot, err := c.Fetch(context.Background(), nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(snapshot.Entities) != 0 || len(snapshot.Sections) != 1 || snapshot.Sections[0].Error != "" {
		t.Errorf("snapshot = %+v", snapshot)
	}
}

// TestFetchRealInstance reads the full /metrics body of a real Uptime Kuma
// 1.23.17 with one HTTPS monitor (host name replaced): Node.js default metrics,
// histograms with le labels, and "null" placeholders for unset labels.
func TestFetchRealInstance(t *testing.T) {
	c := newTestConnector(t, fixture(t, "metrics_v1_23_17_one_monitor.txt"), "uk1_test")
	snapshot, err := c.Fetch(context.Background(), nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if snapshot.Metadata["uptimekuma_version"] != "1.23.17" || len(snapshot.Entities) != 2 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	monitor, cert := snapshot.Entities[0], snapshot.Entities[1]
	if monitor.Kind != monitorKind || monitor.Name != "Portfolio" || monitor.Hostname != "portfolio.example.com" ||
		monitor.Attributes["status"] != "up" || monitor.Attributes["cert_days_remaining"] != 38.0 {
		t.Errorf("monitor = %+v", monitor)
	}
	if cert.Kind != certificateKind || cert.ExternalID != "portfolio.example.com:443" {
		t.Errorf("certificate = %+v", cert)
	}
	notAfter, err := time.Parse(time.RFC3339, cert.Attributes["not_after"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// Any time on the sync day, days left must equal Uptime Kuma's count.
	for _, now := range []time.Time{
		time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
		c.now(),
		time.Date(2026, 12, 3, 23, 59, 58, 0, time.UTC),
	} {
		if got := compliance.DaysLeft(notAfter, now); got != 38 {
			t.Errorf("DaysLeft at %s = %d, want 38", now, got)
		}
	}
}

func TestFetchRejectsOtherExporters(t *testing.T) {
	c := newTestConnector(t, "# TYPE node_load1 gauge\nnode_load1 0.5\n", "uk1_test")
	var malformed *connector.MalformedResponseError
	if err := c.Validate(context.Background(), nil); !errors.As(err, &malformed) {
		t.Fatalf("Validate = %v, want MalformedResponseError", err)
	}
}

func TestFetchBadKey(t *testing.T) {
	c := newTestConnector(t, fixture(t, "metrics_v1.txt"), "another key")
	var auth *connector.AuthError
	if err := c.Validate(context.Background(), nil); !errors.As(err, &auth) {
		t.Fatalf("Validate = %v, want AuthError", err)
	}
}
