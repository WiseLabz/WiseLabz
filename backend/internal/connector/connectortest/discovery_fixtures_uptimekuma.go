package connectortest

func init() {
	RegisterDiscoveryFixtures("uptimekuma",
		DiscoveryFixture{
			Name: "entry page", Port: 3001, Path: "/api/entry-page", Match: true,
			Response: Response(200, `{"type":"entryPage","entryPage":"dashboard"}`,
				"Content-Type", "application/json; charset=utf-8", "X-Powered-By", "Express"),
		},
		DiscoveryFixture{
			Name: "entry page set to a status page", Port: 3001, Path: "/api/entry-page", Match: true,
			Response: Response(200, `{"type":"entryPage","entryPage":"statusPage-home","statusPageSlug":"home"}`,
				"Content-Type", "application/json; charset=utf-8"),
		},
		DiscoveryFixture{
			Name: "single-page app fallback (not recognised)", Port: 3001, Path: "/api/entry-page", Match: false,
			Response: Response(200, `<!DOCTYPE html><html><head><title>Uptime Kuma</title></head></html>`,
				"Content-Type", "text/html"),
		},
		DiscoveryFixture{
			Name: "other JSON service on 3001 (not recognised)", Port: 3001, Path: "/api/entry-page", Match: false,
			Response: Response(200, `{"type":"error","message":"not found"}`, "Content-Type", "application/json"),
		},
	)
}
