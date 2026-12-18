package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func fuzzToolNames(t *testing.T, h *harness) []string {
	t.Helper()
	var names []string
	for tool, err := range h.session.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, tool.Name)
	}
	return names
}

// FuzzToolRawArguments: any bytes as the arguments of any tool never panic the server, and the
// session still serves a read afterwards. Arguments that break the input schema are answered
// with a protocol error, never a crash.
func FuzzToolRawArguments(f *testing.F) {
	f.Add(uint8(0), []byte(`{}`))
	f.Add(uint8(1), []byte(`{"serialNumber":"R1"}`))
	f.Add(uint8(4), []byte(`{"kind":"ROBOT_BATTERY","target":"R1","value":150}`))
	f.Add(uint8(5), []byte(`{"kind":"ASRS_UNIT","target":"ASRS1","aisle":-1}`))
	f.Add(uint8(8), []byte(`{"confirm":true}`))
	f.Add(uint8(2), []byte(`null`))
	f.Add(uint8(3), []byte(`[1,2`))
	f.Fuzz(func(t *testing.T, tool uint8, args []byte) {
		h := newHarness(t)
		names := fuzzToolNames(t, h)
		name := names[int(tool)%len(names)]
		var raw any
		if json.Valid(args) {
			raw = json.RawMessage(args)
		} else {
			raw = string(args)
		}
		_, _ = h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: raw})
		res, err := h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: "list_robots", Arguments: map[string]any{}})
		if err != nil || res.IsError {
			t.Fatalf("after %s(%q) list_robots fails: %v %v", name, args, err, res)
		}
	})
}

// FuzzFaultToolArguments: schema-valid arguments of the fault tools are always answered with a
// tool result, never a protocol error; a failure is a slugged "<slug>: <detail>" line without
// CR or LF, so a model-supplied target cannot forge a log line; a dry run changes nothing.
func FuzzFaultToolArguments(f *testing.F) {
	f.Add("ROBOT_BLOCKED", "R1", 0, "", 0.0, false, true, true)
	f.Add("ASRS_UNIT", "ASRS1", 1, "", 0.0, true, false, true)
	f.Add("ASRS_NO_READ", "ASRS1", 0, "OUT1", 0.0, true, false, false)
	f.Add("ROBOT_BATTERY", "R1", 0, "", 5.0, true, false, true)
	f.Add("ROBOT_BLOCKED", "a\nb", 0, "", 0.0, false, false, true)
	f.Add("NOPE", "x\r\ny", -3, "p\n", -1.5, false, false, false)
	f.Fuzz(func(t *testing.T, kind, target string, aisle int, port string, value float64, hasValue, dryRun, inject bool) {
		h := newHarness(t)
		args := map[string]any{"kind": kind, "target": target, "aisle": aisle, "port": port, "dry_run": dryRun}
		name := "clear_fault"
		if inject {
			name = "inject_fault"
			if hasValue {
				args["value"] = value
			}
		}
		before := len(h.eng.ActiveFaults())
		res, err := h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s(%v): protocol error %v", name, args, err)
		}
		if res.IsError {
			msg := text(res)
			slug, _, ok := strings.Cut(msg, ": ")
			if !ok || slug == "" || strings.ContainsAny(msg, "\r\n") {
				t.Fatalf("%s(%v): error text %q is not a one-line slugged error", name, args, msg)
			}
			if slug == "internal-error" {
				t.Fatalf("%s(%v): an internal error for schema-valid arguments: %q", name, args, msg)
			}
		}
		if dryRun && len(h.eng.ActiveFaults()) != before {
			t.Fatalf("a dry run of %s(%v) changed the active faults", name, args)
		}
	})
}
