package architecture

// Equipment-emulator fitness rules for the MCP surface (ADR 0007). They sit next
// to the fleet's TestMCPAdapterDependencyRule (fitness_test.go) and the agent
// authority sensors (mcp_authority_fitness_test.go), and record the ONE deliberate
// deviation from the fleet rule "MCP is a separate cmd/mcp binary": the emulator's
// state lives in its process memory, so cmd/emulator serves the MCP adapter on a
// second listener (MCP_ADDR) and there is NO cmd/mcp.
//
//   - TestMCPAdapterStaysInsideTheEmulatorBoundary: the adapter imports no sibling
//     adapter (admin REST, MQTT, telegram, VDA 5050, outbound), no Kafka or SQL
//     client, and makes no outbound HTTP call (the emulator calls no sibling, and
//     has no Kafka or Postgres; ADR 0001).
//   - TestMCPAdapterIsWiredOnlyByTheEmulatorCommand: cmd/emulator is the one
//     importer, there is no cmd/mcp, and the emulator does wire it.
//   - TestMCPBoundarySensorBites: the detectors can fail.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	mcpAdapterImport = modulePath + "/internal/adapters/inbound/mcp"
	cmdDir           = "../../cmd"
)

// forbiddenForMCP are import path prefixes the MCP adapter must not use.
var forbiddenForMCP = []string{
	modulePath + "/internal/adapters/inbound/http", // never the admin REST adapter: both sit over the same use cases
	modulePath + "/internal/adapters/mqtt",
	modulePath + "/internal/adapters/telegram",
	modulePath + "/internal/adapters/vda5050",
	modulePath + "/internal/adapters/outbound",
	"github.com/segmentio/kafka-go", "github.com/IBM/sarama", "github.com/confluentinc/confluent-kafka-go", "github.com/twmb/franz-go",
	"database/sql", "github.com/jackc/pgx", "github.com/lib/pq",
	"github.com/eclipse/paho.mqtt.golang", // robots and PLCs are commanded only by their MQTT peers
}

// httpClientUses are net/http selectors that start an outbound call.
var httpClientUses = map[string]bool{
	"Client": true, "DefaultClient": true, "DefaultTransport": true, "Transport": true,
	"Get": true, "Head": true, "Post": true, "PostForm": true, "NewRequest": true, "NewRequestWithContext": true,
}

// mcpBoundaryViolations parses one source and reports each forbidden import and
// each outbound net/http use.
func mcpBoundaryViolations(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	out, httpName, err := forbiddenImports(fset, f)
	if err != nil {
		return nil, err
	}
	return append(out, outboundHTTPUses(fset, f, httpName)...), nil
}

// forbiddenImports reports each import of forbiddenForMCP and returns the local name
// net/http is imported under ("" when it is not).
func forbiddenImports(fset *token.FileSet, f *ast.File) (findings []string, httpName string, err error) {
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, "", err
		}
		for _, bad := range forbiddenForMCP {
			if path == bad || strings.HasPrefix(path, bad+"/") {
				findings = append(findings, fmt.Sprintf("%s imports %s", fset.Position(imp.Pos()), path))
			}
		}
		if path == "net/http" {
			httpName = "http"
			if imp.Name != nil {
				httpName = imp.Name.Name
			}
		}
	}
	return findings, httpName, nil
}

// outboundHTTPUses reports each net/http selector that starts an outbound call.
func outboundHTTPUses(fset *token.FileSet, f *ast.File, httpName string) []string {
	if httpName == "" {
		return nil
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		se, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := se.X.(*ast.Ident); ok && id.Name == httpName && httpClientUses[se.Sel.Name] {
			out = append(out, fmt.Sprintf("%s calls net/http %s, an outbound HTTP use", fset.Position(se.Pos()), se.Sel.Name))
		}
		return true
	})
	return out
}

func mcpBoundaryViolation(finding string) string {
	return fmt.Sprintf("ARCHITECTURE VIOLATION (MCP boundary rule)\n"+
		"  RULE:    the MCP adapter works over the application layer only, inside the emulator's boundary\n"+
		"  WHAT:    %s\n"+
		"  WHY:     the emulator is test infrastructure (ADR 0001): it speaks MQTT and its admin REST API, calls no sibling, and has no Kafka or Postgres. "+
		"The MCP adapter is a second driving adapter over the SAME use cases as the admin REST API (ADR 0007), so it never imports that adapter, "+
		"and a robot or a PLC is commanded only over MQTT by the systems under test.\n"+
		"  FIX:     go through internal/application/engine (add a use case there if one is missing). Do NOT loosen this test.\n", finding)
}

func TestMCPAdapterStaysInsideTheEmulatorBoundary(t *testing.T) {
	root := "../adapters/inbound/mcp"
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Skip("no internal/adapters/inbound/mcp in this service: nothing to check")
	}
	files := goFilesUnder(t, root, false)
	if len(files) == 0 {
		t.Fatal("internal/adapters/inbound/mcp exists but has no Go sources; the sensor is looking in the wrong place")
	}
	for _, path := range files {
		findings, err := mcpBoundaryViolations(path, nil)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, f := range findings {
			t.Error(mcpBoundaryViolation(f))
		}
	}
}

// importsMCP reports whether the Go source at path imports the MCP adapter.
func importsMCP(filename string, src any) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == mcpAdapterImport {
			return true, nil
		}
	}
	return false, nil
}

func TestMCPAdapterIsWiredOnlyByTheEmulatorCommand(t *testing.T) {
	if _, err := os.Stat(filepath.Join(cmdDir, "mcp")); err == nil {
		t.Error("cmd/mcp exists: ADR 0007 serves MCP from cmd/emulator on a second listener, because all state is in the emulator's memory and a second process would have nothing to read")
	}
	wired := map[string]bool{}
	for _, path := range goFilesUnder(t, cmdDir, false) {
		imports, err := importsMCP(path, nil)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		if imports {
			wired[filepath.ToSlash(filepath.Dir(path))] = true
		}
	}
	var dirs []string
	for d := range wired {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	if len(dirs) != 1 || !strings.HasSuffix(dirs[0], "cmd/emulator") {
		t.Fatalf("the MCP adapter must be imported by cmd/emulator and nothing else under cmd/, got %v", dirs)
	}
}

func TestMCPBoundarySensorBites(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"admin REST adapter", "package mcp\nimport _ \"" + modulePath + "/internal/adapters/inbound/http\"", 1},
		{"its page subpackage", "package mcp\nimport _ \"" + modulePath + "/internal/adapters/inbound/http/page\"", 1},
		{"mqtt adapter", "package mcp\nimport \"" + modulePath + "/internal/adapters/mqtt\"", 1},
		{"paho", "package mcp\nimport mq \"github.com/eclipse/paho.mqtt.golang\"", 1},
		{"telemetry outbound adapter", "package mcp\nimport \"" + modulePath + "/internal/adapters/outbound/telemetry\"", 1},
		{"kafka", "package mcp\nimport \"github.com/segmentio/kafka-go\"", 1},
		{"sql", "package mcp\nimport \"database/sql\"", 1},
		{"pgx subpackage", "package mcp\nimport \"github.com/jackc/pgx/v5/pgxpool\"", 1},
		{"http client", "package mcp\nimport \"net/http\"\nvar _ = http.DefaultClient", 1},
		{"http get", "package mcp\nimport \"net/http\"\nfunc f() { _, _ = http.Get(\"x\") }", 1},
		{"aliased http client", "package mcp\nimport nh \"net/http\"\nvar _ = &nh.Client{}", 1},
		{"engine and domain pass", "package mcp\nimport (\n\t\"" + modulePath + "/internal/application/engine\"\n\t\"" + modulePath + "/internal/domain/robot\"\n)", 0},
		{"serving http passes", "package mcp\nimport \"net/http\"\nfunc f() http.Handler { return nil }\nvar _ = http.StatusOK", 0},
		{"a look-alike path passes", "package mcp\nimport \"" + modulePath + "/internal/adapters/inbound/httpx\"", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mcpBoundaryViolations("src.go", tc.src)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("findings = %v, want %d", got, tc.want)
			}
		})
	}
	t.Run("importsMCP", func(t *testing.T) {
		yes, _ := importsMCP("a.go", "package main\nimport _ \""+mcpAdapterImport+"\"")
		no, _ := importsMCP("b.go", "package main\nimport _ \""+mcpAdapterImport+"x\"")
		if !yes || no {
			t.Fatalf("importsMCP = %v, %v", yes, no)
		}
	})
}
