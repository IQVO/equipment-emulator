package config

import (
	"os"
	"path/filepath"
	"strings"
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

// SCENARIO_HISTORY (ADR 0008): how many scenario runs are kept in memory.
func TestLoadScenarioHistory(t *testing.T) {
	writeWorld(t)
	for name, tc := range map[string]struct {
		val     string
		want    int
		wantErr bool
	}{
		"unset keeps the default": {"", 20, false},
		"a number is honoured":    {"5", 5, false},
		"zero is refused":         {"0", 0, true},
		"negative is refused":     {"-1", 0, true},
		"not a number is refused": {"many", 0, true},
		"above the maximum":       {"1001", 0, true},
		"the maximum is allowed":  {"1000", 1000, false},
		"spaces are not a number": {" 5", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.val != "" {
				t.Setenv("SCENARIO_HISTORY", tc.val)
			}
			c, err := Load()
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "SCENARIO_HISTORY") {
					t.Fatalf("err = %v, want one naming SCENARIO_HISTORY", err)
				}
				return
			}
			if err != nil || c.ScenarioHistory != tc.want {
				t.Fatalf("history = %d, err %v, want %d", c.ScenarioHistory, err, tc.want)
			}
		})
	}
}

// The scenarios of the world file are validated at load: a bad one stops the boot
// with a message naming the scenario and the step.
func TestLoadValidatesTheScenariosOfTheWorldFile(t *testing.T) {
	load := func(scenarios string) (Config, error) {
		world := filepath.Join(t.TempDir(), "world.yaml")
		body := "robots:\n  - manufacturer: EMU\n    serialNumber: R1\n    speed: 1\nasrs: []\n" + scenarios
		if err := os.WriteFile(world, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WORLD_FILE", world)
		return Load()
	}
	c, err := load("scenarios:\n  - name: block-r1\n    description: a block\n    seed: 3\n    steps:\n" +
		"      - {atSimSeconds: 5, kind: inject_fault, faultKind: ROBOT_BLOCKED, target: R1}\n" +
		"      - {atSimSeconds: 9, kind: clear_fault, faultKind: ROBOT_BLOCKED, target: R1}\n")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.World.CompileScenarios()
	if err != nil || len(got) != 1 || got[0].Name != "block-r1" || got[0].Seed != 3 || len(got[0].Steps) != 2 {
		t.Fatalf("scenarios = %+v, %v", got, err)
	}
	for name, body := range map[string]string{
		"unknown fault kind": "scenarios:\n  - name: x\n    steps:\n      - {atSimSeconds: 1, kind: inject_fault, faultKind: ROBOT_EXPLODES, target: R1}\n",
		"unknown target":     "scenarios:\n  - name: x\n    steps:\n      - {atSimSeconds: 1, kind: inject_fault, faultKind: ROBOT_BLOCKED, target: R9}\n",
		"missing time":       "scenarios:\n  - name: x\n    steps:\n      - {kind: inject_fault, faultKind: ROBOT_BLOCKED, target: R1}\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(body)
			if err == nil || !strings.Contains(err.Error(), "WORLD_FILE") || !strings.Contains(err.Error(), `scenario "x" step 1`) {
				t.Fatalf("err = %v, want one naming WORLD_FILE and scenario x step 1", err)
			}
		})
	}
}

// The example world file ships a scenario, and it builds.
func TestTheExampleWorldDeclaresAScenarioThatBlocksARobotAndClearsIt(t *testing.T) {
	t.Setenv("WORLD_FILE", "../../config/world.example.yaml")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	scs, err := c.World.CompileScenarios()
	if err != nil || len(scs) == 0 {
		t.Fatalf("the example world declares no valid scenario: %v", err)
	}
	var found bool
	for _, sc := range scs {
		if sc.Name == "block-and-clear-r1" && len(sc.Steps) == 2 && sc.Steps[0].Fault.Kind == "ROBOT_BLOCKED" && sc.Steps[1].Op == "clear_fault" {
			found = true
		}
	}
	if !found {
		t.Fatalf("scenario block-and-clear-r1 is missing from the example world: %+v", scs)
	}
}
