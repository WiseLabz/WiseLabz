package compliance_test

import (
	"testing"

	"github.com/WiseLabz/wiselabz/internal/compliance"
	_ "github.com/WiseLabz/wiselabz/internal/connector/all"
)

// TestPacksValidateAgainstCatalog checks every embedded pack rule against the
// attribute catalog of the registered connectors, the same check a pack
// install runs, so a typo in a pack fails here rather than at install time.
func TestPacksValidateAgainstCatalog(t *testing.T) {
	packs, err := compliance.LoadPacks()
	if err != nil {
		t.Fatal(err)
	}
	catalog := realCatalog()
	for _, pack := range packs {
		for _, rule := range pack.Rules {
			if err := compliance.Validate(rule, catalog); err != nil {
				t.Errorf("pack %s rule %q: %v", pack.ID, rule.Name, err)
			}
		}
	}
}

func TestUptimeCoveragePack(t *testing.T) {
	pack, ok, err := compliance.FindPack("uptime-coverage")
	if err != nil || !ok {
		t.Fatalf("FindPack(uptime-coverage) = %v, %v", ok, err)
	}
	var unknownIP compliance.Rule
	for _, rule := range pack.Rules {
		if rule.ConnectorType == "uptimekuma" {
			unknownIP = rule
		}
	}
	snapshot := compliance.Snapshot{Entities: []compliance.Entity{
		{Kind: "monitor", Name: "nas", IP: "192.0.2.10", Attributes: map[string]any{"target_is_ip": true}},
		{Kind: "monitor", Name: "gone", IP: "192.0.2.99", Attributes: map[string]any{"target_is_ip": true}},
		{Kind: "monitor", Name: "site", Hostname: "example.com", Attributes: map[string]any{"target_is_ip": false}},
	}}
	related := compliance.RelatedEntities{
		"uptimekuma": {{Kind: "monitor", IP: "192.0.2.99"}},
		"proxmox":    {{Kind: "vm", Name: "nas", IP: "192.0.2.10"}},
	}
	matches, skipped := compliance.EvaluateWithRelated(unknownIP, snapshot, related)
	if skipped || len(matches) != 1 || matches[0].Name != "gone" {
		t.Fatalf("matches = %v, skipped = %v, want [gone]", matches, skipped)
	}
}
