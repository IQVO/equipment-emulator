package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mimeTypeJSON is the MIME type of every resource this server serves.
const mimeTypeJSON = "application/json"

// robotURITemplate is the ONE resource this server offers (Agentic Standard v2,
// AS-3): the read model of one robot, the same view get_robot answers, loadable
// without a tool call. Bounded by construction: one robot, fixed fields, JSON text.
const (
	robotURIScheme   = "warehouse://equipment-emulator/robots/"
	robotURITemplate = robotURIScheme + "{serialNumber}"
)

// registerResources adds the resource surface (read-only by nature, L1). No
// resource ever writes: Deps reaches the fault and reset use cases only through
// the L3 tools.
func (d Deps) registerResources(server *mcp.Server) {
	server.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: robotURITemplate,
		Name:        "simulated robot",
		Description: "The current state of one simulated robot (connection, order, position, battery, load, reported errors and injected faults), the same view as get_robot. An unknown serial number is an error.",
		MIMEType:    mimeTypeJSON,
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		serial, err := parseRobotURI(req.Params.URI)
		if err != nil {
			return nil, err
		}
		v, err := d.robotView(serial)
		if err != nil {
			return nil, err
		}
		return resourceResult(req.Params.URI, v)
	})
}

// resourceResult marshals one read model into the resource's text contents.
func resourceResult(uri string, view any) (*mcp.ReadResourceResult, error) {
	body, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mimeTypeJSON, Text: string(body)}},
	}, nil
}

// parseRobotURI extracts the serial number from a
// warehouse://equipment-emulator/robots/{serialNumber} URI. The id is
// model-supplied and therefore untrusted: a malformed URI or an empty id is
// rejected rather than silently defaulted.
func parseRobotURI(uri string) (string, error) {
	rest, ok := strings.CutPrefix(uri, robotURIScheme)
	if !ok {
		return "", fmt.Errorf("resource uri %q must start with %q", logReplacer.Replace(uri), robotURIScheme)
	}
	if rest == "" || strings.Contains(rest, "/") {
		return "", fmt.Errorf("resource uri %q must carry exactly one non-empty serialNumber after %q", logReplacer.Replace(uri), robotURIScheme)
	}
	return rest, nil
}
