package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	world := filepath.Join(dir, "world.yaml")
	_ = os.WriteFile(world, []byte("robots:\n  - manufacturer: EMU\n    serialNumber: R1\n    speed: 1\nasrs: []\n"), 0o600)
	t.Setenv("WORLD_FILE", world)
	t.Setenv("SIM_SPEED", "10")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.SimSpeed != 10 || c.TickInterval != 100*time.Millisecond || c.World.Robots[0].SerialNumber != "R1" || c.MQTTURL != "tcp://localhost:1883" {
		t.Fatalf("config = %+v", c)
	}
	t.Setenv("SIM_SPEED", "0")
	if _, err := Load(); err == nil {
		t.Fatal("zero speed must fail")
	}
}

func writeWorld(t *testing.T) {
	t.Helper()
	world := filepath.Join(t.TempDir(), "world.yaml")
	if err := os.WriteFile(world, []byte("robots:\n  - manufacturer: EMU\n    serialNumber: R1\n    speed: 1\nasrs: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORLD_FILE", world)
}

// MCP_ADDR (ADR 0007): unset means :8090, an explicit empty string disables the
// MCP listener, any other value is the listen address.
func TestLoadMCPAddr(t *testing.T) {
	writeWorld(t)
	for name, tc := range map[string]struct {
		set  bool
		val  string
		want string
	}{
		"unset defaults to :8090":      {false, "", ":8090"},
		"empty disables":               {true, "", ""},
		"explicit address is honoured": {true, "127.0.0.1:9000", "127.0.0.1:9000"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.set {
				t.Setenv("MCP_ADDR", tc.val)
			} else if old, had := os.LookupEnv("MCP_ADDR"); had {
				_ = os.Unsetenv("MCP_ADDR")
				t.Cleanup(func() { _ = os.Setenv("MCP_ADDR", old) })
			}
			c, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if c.MCPAddr != tc.want {
				t.Fatalf("MCPAddr = %q, want %q", c.MCPAddr, tc.want)
			}
		})
	}
}

func TestLoadMCPAddrMustDifferFromHTTPAddr(t *testing.T) {
	writeWorld(t)
	t.Setenv("HTTP_ADDR", ":8080")
	t.Setenv("MCP_ADDR", ":8080")
	if _, err := Load(); err == nil {
		t.Fatal("the admin and MCP listeners on one address must fail at boot")
	}
}
