package mcp_test

import (
	"encoding/json"
	"flag"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// update regenerates testdata/tool_registry.golden.json:
//
//	go test ./internal/adapters/inbound/mcp -run TestToolRegistryGolden -update
var update = flag.Bool("update", false, "rewrite the MCP tool registry golden file")

// wantTools is the curated tool set (docs/adr/0007, extended by docs/adr/0008) and the authority level each declares.
var wantTools = map[string]string{
	"list_robots": "L1", "get_robot": "L1", "get_asrs": "L1", "list_faults": "L1", "get_clock": "L1",
	"inject_fault": "L3", "clear_fault": "L3", "reset_world": "L3",
	"list_scenarios": "L1", "get_scenario_result": "L1", "explain_robot": "L1", "run_scenario": "L3",
}

// maxTools is the tool budget. Raising it is a deliberate, reviewed act: ADR 0007
// set it at eight, ADR 0008 raised it to twelve for the scenario tools and explain_robot.
const maxTools = 12

// forbiddenSeams are the engine members the adapter must never reference: the
// commands that belong to MQTT (orders, instant actions, PLC jobs), the seeding
// and port placement of the admin API, and the clock and announce drivers
// (docs/adr/0007: an agent changes faults and resets the world, nothing else).
var forbiddenSeams = []string{
	"HandleOrder", "HandleInstantActions", "SubmitJob", "CancelJob", "UnitStates",
	"Seed", "PlaceAtPort", "Step", "Announce", "AnnounceRobot", "InjectFault",
}

// seamViolations returns one message per forbidden identifier src CALLS. It tokenises
// src, so a comment or a string that merely names a seam is not a reference, and an
// identifier that is not followed by "(" is not a call: the scenario views have a
// field called Seed and a number called Step (ADR 0008), which are data of the
// scenario, not the engine's Seed and Step. A method value (f := e.Seed) is no
// bypass: it needs the method in the Emulator interface, and
// TestOnlyTheFaultResetScenarioAndGroundTruthUseCasesAreInTheEmulatorSeam pins that list.
func seamViolations(src, name string) []string {
	called := map[string]bool{}
	fset := token.NewFileSet()
	file := fset.AddFile(name, fset.Base(), len(src))
	var sc scanner.Scanner
	sc.Init(file, []byte(src), func(token.Position, string) {}, 0)
	prev := ""
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.LPAREN && prev != "" {
			called[prev] = true
		}
		prev = ""
		if tok == token.IDENT {
			prev = lit
		}
	}
	var out []string
	for _, seam := range forbiddenSeams {
		if called[seam] {
			out = append(out, name+" calls "+seam+", which the MCP surface must not use (docs/adr/0007)")
		}
	}
	return out
}

// adapterSources returns every non-test Go source of the adapter.
func adapterSources(t *testing.T) []struct{ name, src string } {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var out []struct{ name, src string }
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, struct{ name, src string }{e.Name(), string(src)})
	}
	if len(out) == 0 {
		t.Fatal("no non-test sources found in the adapter: the sensor is looking in the wrong place")
	}
	return out
}

var (
	toolNaming = regexp.MustCompile(`^[a-z]+(_[a-z]+)+$`)
	// arguments are lowerCamelCase like the REST contract, except dry_run, which ADR 0007 and
	// the fleet's contracts pin by name.
	argNaming = regexp.MustCompile(`^([a-z][a-zA-Z0-9]*|dry_run)$`)
)

// The advertised tool set is exactly the curated one, within the budget,
// snake_case verb_noun, described, authority-tagged, annotated by authority
// (reads read-only; writes not, reset_world alone destructive) and every argument
// is named by the convention and documented.
func TestToolSurface(t *testing.T) {
	h := newHarness(t)
	res, err := h.session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) > maxTools {
		t.Fatalf("advertised %d tools, over the budget of %d", len(res.Tools), maxTools)
	}
	got := map[string]string{}
	for _, tool := range res.Tools {
		level, _ := tool.Meta["com.warehouse/authority"].(string)
		got[tool.Name] = level
		checkToolMetadata(t, tool, level)
		checkToolArguments(t, tool)
	}
	if len(got) != len(wantTools) {
		t.Fatalf("advertised tools %v, want exactly %v", got, wantTools)
	}
	for name, level := range wantTools {
		if got[name] != level {
			t.Errorf("tool %s declares %q, want %q", name, got[name], level)
		}
	}
}

func checkToolMetadata(t *testing.T, tool *sdk.Tool, level string) {
	t.Helper()
	if !toolNaming.MatchString(tool.Name) {
		t.Errorf("tool %q is not snake_case verb_noun", tool.Name)
	}
	if tool.Description == "" {
		t.Errorf("tool %q has no description", tool.Name)
	}
	if tool.Annotations == nil {
		t.Errorf("tool %q has no annotations", tool.Name)
		return
	}
	a := tool.Annotations
	if a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("tool %q is not closed-world: the simulated world is the emulator's own", tool.Name)
	}
	if level == "L1" {
		if !a.ReadOnlyHint || !a.IdempotentHint {
			t.Errorf("L1 tool %q must be annotated read-only and idempotent: %+v", tool.Name, a)
		}
		return
	}
	if a.ReadOnlyHint {
		t.Errorf("%s tool %q is annotated read-only", level, tool.Name)
	}
	destructive := a.DestructiveHint != nil && *a.DestructiveHint
	if destructive != (tool.Name == "reset_world") {
		t.Errorf("tool %q destructive=%v: only reset_world is destructive", tool.Name, destructive)
	}
	// L3: every write can be proposed first (dry_run) and says so in its description.
	props := inputProperties(tool)
	if _, ok := props["dry_run"]; !ok {
		t.Errorf("L3 tool %q has no dry_run argument", tool.Name)
	}
	if !strings.Contains(tool.Description, "dry_run") || !strings.Contains(tool.Description, "L3") {
		t.Errorf("L3 tool %q must say L3 and dry_run in its description", tool.Name)
	}
}

func inputProperties(tool *sdk.Tool) map[string]any {
	schema, _ := tool.InputSchema.(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	return props
}

func checkToolArguments(t *testing.T, tool *sdk.Tool) {
	t.Helper()
	for arg, p := range inputProperties(tool) {
		if !argNaming.MatchString(arg) {
			t.Errorf("tool %q argument %q is not lowerCamelCase (or dry_run)", tool.Name, arg)
		}
		if d, _ := p.(map[string]any)["description"].(string); d == "" {
			t.Errorf("tool %q argument %q has no description", tool.Name, arg)
		}
	}
	schema, _ := tool.InputSchema.(map[string]any)
	required, _ := schema["required"].([]any)
	for _, r := range required {
		if r == "dry_run" || r == "confirm" {
			t.Errorf("tool %q marks %s required: an optional flag is published as optional", tool.Name, r)
		}
	}
}

// The forbidden-seam sensor must be able to fail, and must not flag the adapter's own sources.
func TestSeamSensorFailsOnForbiddenSeams(t *testing.T) {
	for _, seam := range forbiddenSeams {
		if got := seamViolations("d.Emulator."+seam+"(ctx)", "fixture.go"); len(got) != 1 {
			t.Errorf("seam %s was not flagged: %v", seam, got)
		}
	}
	if got := seamViolations("d.Emulator.ApplyFault(ctx, f, true); d.Emulator.ResetWorld(ctx, true); a.SeedLike // Step Seed\nx := \"HandleOrder\"", "fixture.go"); len(got) != 0 {
		t.Errorf("the allowed use cases were flagged: %v", got)
	}
	// ADR 0008: data called Seed or Step is not the engine's use case
	if got := seamViolations("v := view{Seed: s.Seed, Step: st.Step}\ntype view struct {\n\tSeed int64\n\tStep int\n}", "fixture.go"); len(got) != 0 {
		t.Errorf("a field named like a seam was flagged: %v", got)
	}
	// a call split over lines, or spaced, is still a call
	if got := seamViolations("d.Emulator.Step (\n\tctx, dt)", "fixture.go"); len(got) != 1 {
		t.Errorf("a spaced call was not flagged: %v", got)
	}
	for _, src := range adapterSources(t) {
		for _, v := range seamViolations(src.src, src.name) {
			t.Error(v)
		}
	}
}

// The injected-faults engine seam is the REST path (InjectFault); this adapter goes through
// ApplyFault so a dry run and the change share one description. The scenario runs and the
// ground truth (ADR 0008) are the only other members: nothing that orders, seeds or steps.
func TestOnlyTheFaultResetScenarioAndGroundTruthUseCasesAreInTheEmulatorSeam(t *testing.T) {
	src, err := os.ReadFile("tools.go")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(src), "type Emulator interface {")
	end := strings.Index(string(src)[start:], "\n}\n")
	var methods []string
	for _, line := range strings.Split(string(src)[start:start+end], "\n")[1:] {
		methods = append(methods, strings.TrimSpace(line[:strings.Index(line+"(", "(")]))
	}
	sort.Strings(methods)
	want := "ActiveFaults,ApplyFault,Asrs,Causes,Clock,IsDisconnected,ResetWorld,Robots,RunScenario,ScenarioResult,ScenarioRuns,Scenarios"
	if strings.Join(methods, ",") != want {
		t.Fatalf("the Emulator seam is %v, want exactly %s", methods, want)
	}
}

// TestToolRegistryGolden pins the whole advertised registry (names, descriptions,
// annotations, input AND output schemas) byte for byte, so any change to what an MCP
// client sees shows up as a reviewed golden diff.
func TestToolRegistryGolden(t *testing.T) {
	h := newHarness(t)
	res, err := h.session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	sort.Slice(res.Tools, func(i, j int) bool { return res.Tools[i].Name < res.Tools[j].Name })
	got, err := json.MarshalIndent(res.Tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')

	path := filepath.Join("testdata", "tool_registry.golden.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("the MCP tool registry drifted from %s; review the change and re-run with -update.\ngot:\n%s", path, got)
	}
}
