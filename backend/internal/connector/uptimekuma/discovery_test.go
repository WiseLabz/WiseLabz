package uptimekuma_test

import (
	"testing"

	"github.com/WiseLabz/wiselabz/internal/connector/connectortest"
	_ "github.com/WiseLabz/wiselabz/internal/connector/uptimekuma"
)

func TestDiscovery(t *testing.T) { connectortest.RunDiscovery(t, "uptimekuma") }
