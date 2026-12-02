package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Authority levels (Agentic Standard v2, AS-1). Every registered tool declares
// exactly one of these in its Meta under authorityMetaKey; the fleet rule is
// in warehouse-docs agents/fleet/agent-authority.md. The five reads here are
// L1 (they change nothing). inject_fault, clear_fault and reset_world are L3:
// they change the simulated world, a human confirmation sits between the
// proposal and the call, and the dry_run argument is how a caller proposes
// (ADR 0007). L2 and L4 are declared on purpose, unused: the fleet's pinned
// declaration shape is the SAME const ladder in every repo.
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
	// authorityL2 is a pure recommendation: computes a proposal, changes nothing.
	authorityL2 = "L2" //nolint:unused // fleet-pinned shape; no L2 tool on this surface
	// authorityL3 changes state on human approval; the caller is accountable.
	authorityL3 = "L3"
	// authorityL4 changes state inside an envelope an ADR of this context grants; none does.
	authorityL4 = "L4" //nolint:unused // fleet-pinned shape; no L4 tool on this surface
)

// authorityMeta is the Meta a tool registers to declare its authority level.
func authorityMeta(level string) mcp.Meta {
	return mcp.Meta{authorityMetaKey: level}
}
