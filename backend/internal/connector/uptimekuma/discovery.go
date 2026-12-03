package uptimekuma

import "github.com/WiseLabz/wiselabz/internal/connector"

// discovery finds Uptime Kuma on its default port by its entry-page endpoint,
// which answers without authentication.
var discovery = &connector.DiscoveryHint{
	Probes: []connector.DiscoveryProbe{
		{Port: 3001, Scheme: "http", Path: "/api/entry-page", Match: matchDiscovery},
	},
	URLTemplate: "{scheme}://{host}:{port}",
}

// matchDiscovery accepts the JSON object Uptime Kuma returns from
// /api/entry-page: {"type":"entryPage","entryPage":"dashboard"}.
func matchDiscovery(r connector.DiscoveryResponse) bool {
	if r.Status != 200 {
		return false
	}
	body := r.JSONObject()
	if body == nil {
		return false
	}
	kind, _ := body["type"].(string)
	_, hasEntry := body["entryPage"]
	return kind == "entryPage" && hasEntry
}
