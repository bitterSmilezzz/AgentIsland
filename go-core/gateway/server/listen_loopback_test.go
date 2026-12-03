package server

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// TestNewRefusesANonLoopbackListener pins the only thing standing between the
// gateway and a public listener.
//
// Serve() does not re-check the address: it formats cfg.Listen into an address
// and calls net.Listen. The refusal therefore lives entirely in New(), through
// config.Validate. The config package has its own tests for Validate, Publish
// and Update, so dropping or reordering that call inside New would leave every
// one of them green while Serve() started accepting connections from anywhere —
// "exposure is not supported" would become a comment instead of a guard.
func TestNewRefusesANonLoopbackListener(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "192.168.1.10", "::"} {
		t.Run(host, func(t *testing.T) {
			cfg := testConfig("http://127.0.0.1:1/v1")
			cfg.Listen = config.Listen{Host: host, Port: 18372}
			l, err := ledger.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s, err := New(cfg, l, func(string) (string, error) { return "secret", nil })
			if err == nil {
				t.Fatalf("New accepted a %s listener; Serve would publish it", host)
			}
			if s != nil {
				t.Fatal("a rejected configuration must not yield a server")
			}
			if !strings.Contains(err.Error(), "loopback") {
				t.Fatalf("refusal does not name the reason: %v", err)
			}
		})
	}
}
