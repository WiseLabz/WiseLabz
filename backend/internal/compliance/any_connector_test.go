package compliance

import (
	"errors"
	"slices"
	"testing"
)

func anyIPRule() Rule {
	return Rule{
		ConnectorType: "docker",
		EntityKind:    "container",
		Conditions:    []Condition{{Attribute: "name", Op: "exists", Value: true}},
		Related: []RelatedClause{{
			Mode:          ModeRequires,
			ConnectorType: AnyConnectorType,
			EntityKind:    AnyEntityKind,
			Join:          Join{SourceField: "ip", RelatedField: "ip"},
		}},
	}
}

func TestValidateAnyConnectorClause(t *testing.T) {
	if err := Validate(anyIPRule(), testCatalog()); err != nil {
		t.Fatalf("Validate(valid any clause) = %v", err)
	}
	tests := []struct {
		name  string
		edit  func(*RelatedClause)
		field string
	}{
		{"concrete kind", func(c *RelatedClause) { c.EntityKind = "vm" }, "related[0].entityKind"},
		{"conditions", func(c *RelatedClause) {
			c.Conditions = []Condition{{Attribute: "name", Op: "eq", Value: "x"}}
		}, "related[0].conditions"},
		{"attribute join", func(c *RelatedClause) { c.Join.RelatedField = "attributes.name" }, "related[0].join.relatedField"},
		{"bad source field", func(c *RelatedClause) { c.Join.SourceField = "nope" }, "related[0].join.sourceField"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule := anyIPRule()
			tt.edit(&rule.Related[0])
			err := Validate(rule, testCatalog())
			var verr *ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("Validate() = %v, want *ValidationError", err)
			}
			if len(verr.Fields) != 1 || verr.Fields[0].Field != tt.field {
				t.Fatalf("fields = %+v, want %s", verr.Fields, tt.field)
			}
		})
	}
}

func TestEvaluateWithRelatedAnyConnector(t *testing.T) {
	snapshot := Snapshot{Entities: []Entity{
		{Kind: "container", Name: "known", IP: "192.0.2.10", Attributes: map[string]any{"name": "known"}},
		{Kind: "container", Name: "self-only", IP: "192.0.2.20", Attributes: map[string]any{"name": "self-only"}},
		{Kind: "container", Name: "unknown", IP: "192.0.2.30", Attributes: map[string]any{"name": "unknown"}},
		{Kind: "container", Name: "no-ip", Attributes: map[string]any{"name": "no-ip"}},
	}}
	related := RelatedEntities{
		// The rule's own type never satisfies the clause.
		"docker":  {{Kind: "container", Name: "self", IP: "192.0.2.20"}},
		"proxmox": {{Kind: "vm", Name: "vm", IP: "192.0.2.10"}},
		"pbs":     {},
	}

	got, skipped := EvaluateWithRelated(anyIPRule(), snapshot, related)
	if skipped {
		t.Fatal("skipped = true, want false")
	}
	var names []string
	for _, e := range got {
		names = append(names, e.Name)
	}
	if want := []string{"self-only", "unknown", "no-ip"}; !slices.Equal(names, want) {
		t.Fatalf("matches = %v, want %v", names, want)
	}
}

func TestEvaluateWithRelatedAnyConnectorForbids(t *testing.T) {
	rule := anyIPRule()
	rule.Related[0].Mode = ModeForbids
	snapshot := Snapshot{Entities: []Entity{
		{Kind: "container", Name: "clash", IP: "192.0.2.10", Attributes: map[string]any{"name": "clash"}},
		{Kind: "container", Name: "alone", IP: "192.0.2.11", Attributes: map[string]any{"name": "alone"}},
	}}
	got, skipped := EvaluateWithRelated(rule, snapshot, RelatedEntities{"proxmox": {{Kind: "vm", IP: "192.0.2.10"}}})
	if skipped || len(got) != 1 || got[0].Name != "clash" {
		t.Fatalf("got %v skipped %v, want [clash] not skipped", got, skipped)
	}
}

func TestEvaluateWithRelatedAnyConnectorSkipped(t *testing.T) {
	snapshot := Snapshot{Entities: []Entity{{Kind: "container", Name: "a", IP: "192.0.2.1", Attributes: map[string]any{"name": "a"}}}}
	for name, related := range map[string]RelatedEntities{
		"none":     {},
		"own only": {"docker": {{Kind: "container", IP: "192.0.2.1"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got, skipped := EvaluateWithRelated(anyIPRule(), snapshot, related)
			if !skipped || got != nil {
				t.Fatalf("skipped = %v, got = %v, want skipped", skipped, got)
			}
		})
	}
}

func TestRelatedTypes(t *testing.T) {
	rule := anyIPRule()
	rule.Related = append(rule.Related, RelatedClause{Mode: ModeRequires, ConnectorType: "pbs", EntityKind: "backup_job"})
	got := RelatedTypes(rule, []string{"proxmox", "docker", "pbs", "proxmox"})
	if want := []string{"pbs", "proxmox"}; !slices.Equal(got, want) {
		t.Fatalf("RelatedTypes = %v, want %v", got, want)
	}
	concrete := Rule{ConnectorType: "proxmox", Related: []RelatedClause{{ConnectorType: "pbs"}}}
	if got := RelatedTypes(concrete, []string{"docker"}); !slices.Equal(got, []string{"pbs"}) {
		t.Fatalf("RelatedTypes(concrete) = %v, want [pbs]", got)
	}
}

func TestReadsType(t *testing.T) {
	rule := anyIPRule()
	if !ReadsType(rule, "proxmox") || ReadsType(rule, "docker") {
		t.Fatal("any clause must read every type except the rule's own")
	}
	concrete := Rule{ConnectorType: "proxmox", Related: []RelatedClause{{ConnectorType: "pbs"}}}
	if !ReadsType(concrete, "pbs") || ReadsType(concrete, "docker") {
		t.Fatal("concrete clause must read only its own type")
	}
}
