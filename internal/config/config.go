// Package config reads the emulator's environment and world file.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
)

type Config struct {
	MQTTURL  string
	HTTPAddr string
	// MCPAddr is the listen address of the MCP server (ADR 0007); empty disables it.
	MCPAddr      string
	SimSpeed     float64
	TickInterval time.Duration
	// ScenarioHistory is how many scenario runs are kept in memory (ADR 0008).
	ScenarioHistory int
	World           engine.World
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envSet is env for a variable whose empty value is meaningful: only an unset
// variable falls back to def.
func envSet(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

// DefaultMCPAddr is where the MCP server listens unless MCP_ADDR says otherwise.
const DefaultMCPAddr = ":8090"

func Load() (Config, error) {
	c := Config{MQTTURL: env("MQTT_URL", "tcp://localhost:1883"), HTTPAddr: env("HTTP_ADDR", ":8080"), MCPAddr: envSet("MCP_ADDR", DefaultMCPAddr)}
	if c.MCPAddr != "" && c.MCPAddr == c.HTTPAddr {
		return Config{}, fmt.Errorf("MCP_ADDR and HTTP_ADDR must differ (both %q); set MCP_ADDR to empty to disable the MCP server", c.MCPAddr)
	}
	var err error
	if c.SimSpeed, err = strconv.ParseFloat(env("SIM_SPEED", "1"), 64); err != nil || c.SimSpeed <= 0 {
		return Config{}, fmt.Errorf("SIM_SPEED must be a positive number")
	}
	if c.TickInterval, err = time.ParseDuration(env("TICK_INTERVAL", "100ms")); err != nil || c.TickInterval <= 0 {
		return Config{}, fmt.Errorf("TICK_INTERVAL must be a positive duration")
	}
	if c.ScenarioHistory, err = strconv.Atoi(env("SCENARIO_HISTORY", strconv.Itoa(engine.DefaultScenarioHistory))); err != nil ||
		c.ScenarioHistory < 1 || c.ScenarioHistory > engine.MaxScenarioHistory {
		return Config{}, fmt.Errorf("SCENARIO_HISTORY must be a whole number from 1 to %d", engine.MaxScenarioHistory)
	}
	path := os.Getenv("WORLD_FILE")
	if path == "" {
		return Config{}, fmt.Errorf("WORLD_FILE is required")
	}
	b, err := os.ReadFile(filepath.Clean(path)) //nolint:gosec // the world file path is operator-supplied configuration
	if err != nil {
		return Config{}, err
	}
	if err := yaml.Unmarshal(b, &c.World); err != nil {
		return Config{}, fmt.Errorf("WORLD_FILE: %w", err)
	}
	// a scenario that names an unknown fault kind or target stops the boot (ADR 0008)
	if _, err := c.World.CompileScenarios(); err != nil {
		return Config{}, fmt.Errorf("WORLD_FILE: %w", err)
	}
	return c, nil
}
