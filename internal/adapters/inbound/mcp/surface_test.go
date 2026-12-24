// The MCP surface beyond tools (Agentic Standard v2, AS-3): ONE resource, the
// read model of one robot, and ONE prompt, this service's fault-drill SOP.
// Pinned through the same in-memory client the tool tests use.
package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const robotURI = "warehouse://equipment-emulator/robots/"

// The resource template is advertised with the fleet URI shape and reads the
// same read model as the get_robot tool.
func TestSurface_ResourceTemplateListedAndRead(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})

	listed, err := h.session.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatalf("list resource templates: %v", err)
	}
	if len(listed.ResourceTemplates) != 1 || listed.ResourceTemplates[0].URITemplate != robotURI+"{serialNumber}" ||
		listed.ResourceTemplates[0].MIMEType != "application/json" {
		t.Fatalf("templates = %+v", listed.ResourceTemplates)
	}

	res, err := h.session.ReadResource(ctx, &sdk.ReadResourceParams{URI: robotURI + "R1"})
	if err != nil {
		t.Fatalf("read resource: %v", err)
	}
	if len(res.Contents) != 1 || res.Contents[0].URI != robotURI+"R1" {
		t.Fatalf("contents = %+v", res.Contents)
	}
	var robot struct {
		SerialNumber string `json:"serialNumber"`
		Connected    bool   `json:"connected"`
		Errors       []struct {
			Type string `json:"type"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(res.Contents[0].Text), &robot); err != nil {
		t.Fatalf("resource text is not the robot JSON: %v (%s)", err, res.Contents[0].Text)
	}
	if robot.SerialNumber != "R1" || !robot.Connected || len(robot.Errors) != 1 || robot.Errors[0].Type != "ROBOT_BLOCKED" {
		t.Errorf("robot = %+v, want R1, connected, one ROBOT_BLOCKED error", robot)
	}
}

// A malformed URI and an unknown robot are errors, never silent defaults.
func TestSurface_ResourceRejectsMalformedAndUnknown(t *testing.T) {
	h := newHarness(t)
	for _, uri := range []string{
		"staffing://equipment-emulator/robots/R1",   // wrong scheme
		"warehouse://equipment-emulator/asrs/ASRS1", // wrong model
		robotURI,              // empty serialNumber
		robotURI + "R1/extra", // trailing segment
		robotURI + "R9",       // unknown robot
	} {
		if _, err := h.session.ReadResource(t.Context(), &sdk.ReadResourceParams{URI: uri}); err == nil {
			t.Errorf("read resource %q: expected an error", uri)
		}
	}
}

// The prompt is advertised with its typed argument and returns the SOP text.
func TestSurface_PromptListedAndGet(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()

	listed, err := h.session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("list prompts: %v", err)
	}
	if len(listed.Prompts) != 1 || listed.Prompts[0].Name != "run_fault_drill" {
		t.Fatalf("prompts = %+v, want exactly run_fault_drill", listed.Prompts)
	}
	if len(listed.Prompts[0].Arguments) != 1 || listed.Prompts[0].Arguments[0].Name != "serialNumber" || !listed.Prompts[0].Arguments[0].Required {
		t.Fatalf("prompt arguments = %+v, want one required serialNumber", listed.Prompts[0].Arguments)
	}

	res, err := h.session.GetPrompt(ctx, &sdk.GetPromptParams{Name: "run_fault_drill", Arguments: map[string]string{"serialNumber": "R7"}})
	if err != nil {
		t.Fatalf("get prompt: %v", err)
	}
	if len(res.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(res.Messages))
	}
	sop := res.Messages[0].Content.(*sdk.TextContent).Text
	for _, needle := range []string{"get_robot", "inject_fault", "clear_fault", "dry_run", "reset_world", "confirm=true", `target = "R7"`, "ROBOT_BLOCKED", "ROBOT_FIELD_VIOLATION", "ASRS_NO_READ"} {
		if !strings.Contains(sop, needle) {
			t.Errorf("SOP text does not mention %q", needle)
		}
	}
	if strings.Contains(sop, "{{SERIAL}}") {
		t.Error("the placeholder was not substituted")
	}

	// go-sdk 1.9 validates required prompt arguments at the protocol level: a

	// call without one is rejected before the handler runs, so the handler's

	// placeholder path is no longer reachable through prompts/get.

	if _, err := h.session.GetPrompt(ctx, &sdk.GetPromptParams{Name: "run_fault_drill"}); err == nil || !strings.Contains(err.Error(), "missing required argument") {

		t.Errorf("get prompt without arguments: want the protocol's missing-required-argument error, got %v", err)

	}
}
