package uptimekuma

import (
	"strings"
	"testing"
)

func TestParseExposition(t *testing.T) {
	body := strings.Join([]string{
		"# HELP monitor_status Monitor Status",
		"# TYPE monitor_status gauge",
		`monitor_status{monitor_name="a \"quoted\" \\ name\nnext",monitor_type="http",} 1`,
		"process_start_time_seconds 1700000000 1700000000000",
		"weird_value NaN",
		"",
	}, "\n")
	exp, err := parseExposition([]byte(body))
	if err != nil {
		t.Fatalf("parseExposition: %v", err)
	}
	if !exp.typed["monitor_status"] {
		t.Error("monitor_status TYPE line not recorded")
	}
	if len(exp.samples) != 3 {
		t.Fatalf("samples = %d, want 3", len(exp.samples))
	}
	if got := exp.samples[0].labels["monitor_name"]; got != "a \"quoted\" \\ name\nnext" {
		t.Errorf("unescaped label = %q", got)
	}
	if exp.samples[1].value != 1700000000 {
		t.Errorf("value with timestamp = %v", exp.samples[1].value)
	}
}

func TestParseExpositionRejects(t *testing.T) {
	for name, body := range map[string]string{
		"html":               "<!DOCTYPE html>\n<html></html>",
		"json":               `{"ok":true}`,
		"contract malformed": "{malformed",
		"missing value":      "monitor_status{monitor_name=\"a\"}",
		"bad value":          "monitor_status 1x",
		"unterminated label": `monitor_status{monitor_name="a} 1`,
		"bad label sep":      `monitor_status{a="1" b="2"} 1`,
		"bad timestamp":      "monitor_status 1 soon",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseExposition([]byte(body)); err == nil {
				t.Fatalf("parseExposition(%q) succeeded, want error", body)
			}
		})
	}
}
