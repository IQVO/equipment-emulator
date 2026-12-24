package engine

import (
	"slices"
	"strings"
	"time"
)

// Ground truth for diagnosis (EE-F2, ADR 0008). The emulator knows why a robot
// or an AS/RS is in the state it is in, because it put it there. For each fault
// it keeps when it was injected in simulated time and by what, so that the
// diagnosis of a control agent can be scored against it.

// Source kinds: who injected or cleared a fault.
const (
	SourceManual   = "manual"   // a person or an agent through the admin API or MCP
	SourceScenario = "scenario" // a step of a named scenario run
)

// Via names the surface of a manual change.
const (
	ViaAdminAPI = "admin-api" // POST /faults
	ViaMCP      = "mcp"       // the inject_fault and clear_fault tools
)

// Source says what injected or cleared a fault.
type Source struct {
	Kind     string // SourceManual or SourceScenario
	Via      string // manual only: ViaAdminAPI or ViaMCP
	Scenario string // scenario only: the scenario name
	RunID    string // scenario only: the run
	Step     int    // scenario only: the 1-based step
}

// Cause is the ground truth of one fault: the latest injection of that fault
// (same kind, target, aisle and port), active or already cleared.
type Cause struct {
	Fault      Fault // as injected, normalised
	Active     bool
	InjectedAt time.Time // simulated time
	Source     Source
	ClearedAt  time.Time // simulated time; zero while Active
	ClearedBy  Source    // zero while Active
}

// recordLocked keeps the fault list and the ground truth true to the world, and
// tells the running scenario (if any) what changed. Call it only for a change
// the world accepted. A repeated injection of an active fault keeps its original
// cause; clearing one that was never injected records nothing. The caller holds e.mu.
func (e *Engine) recordLocked(f Fault, src Source) {
	f = normalize(f)
	now := e.clock.Now()
	k := keyOf(f)
	prev, had := e.causes[k]
	was, wasOn := e.faults[k]
	changed := f.Active != wasOn || (f.Active && was != f)
	switch {
	case f.Active && had && prev.Active && prev.Fault == f:
		// repeated: the first injection stays the cause
	case f.Active:
		e.causes[k] = Cause{Fault: f, Active: true, InjectedAt: now, Source: src}
	case had && prev.Active:
		prev.Active, prev.ClearedAt, prev.ClearedBy = false, now, src
		e.causes[k] = prev
	}
	e.record(f)
	e.observeFaultChange(f, src, changed, now)
}

// Causes lists the ground truth of one robot or AS/RS: the latest injection of
// each fault that ever hit it since the world was last reset, the faults still
// active first, then the most recently injected. The list is bounded by the
// faults the world can hold: a new injection replaces the one before it.
func (e *Engine) Causes(target string) []Cause {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []Cause{}
	for _, c := range e.causes {
		if c.Fault.Target == target {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Cause) int {
		switch {
		case a.Active != b.Active && a.Active:
			return -1
		case a.Active != b.Active:
			return 1
		case !a.InjectedAt.Equal(b.InjectedAt):
			return b.InjectedAt.Compare(a.InjectedAt)
		}
		return cmpAll(strings.Compare(string(a.Fault.Kind), string(b.Fault.Kind)), a.Fault.Aisle-b.Fault.Aisle, strings.Compare(a.Fault.Port, b.Fault.Port))
	})
	return out
}
