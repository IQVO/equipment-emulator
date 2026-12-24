package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// The fault use cases behind the agent surface (ADR 0007): what is active, what
// a change would do (dry run), and the change itself. The admin API's
// POST /faults (InjectFault) shares the validation and the record with them.

// ErrNoWorld: ResetWorld was asked for but the engine does not know the world
// file it was built from (Configure was never called).
var ErrNoWorld = errors.New("the engine was not given its world file")

// faultKey identifies one fault: kind and target, plus the aisle of an
// ASRS_UNIT or the port of an ASRS_NO_READ.
type faultKey struct {
	Kind   FaultKind
	Target string
	Aisle  int
	Port   string
}

// normalize drops the fields a kind does not use (the REST body carries all of
// them for every kind), so one fault has one key and one record.
func normalize(f Fault) Fault {
	n := Fault{Kind: f.Kind, Target: f.Target, Active: f.Active}
	switch f.Kind {
	case FaultAsrsUnit:
		n.Aisle = f.Aisle
	case FaultAsrsNoRead:
		n.Port = f.Port
	case FaultRobotBattery:
		n.Value = f.Value
	}
	return n
}

func keyOf(f Fault) faultKey {
	return faultKey{Kind: f.Kind, Target: f.Target, Aisle: f.Aisle, Port: f.Port}
}

// record keeps the fault list true to the world: an accepted active fault is
// stored, an accepted inactive one removes the record. The caller holds e.mu.
func (e *Engine) record(f Fault) {
	f = normalize(f)
	if f.Active {
		e.faults[keyOf(f)] = f
		return
	}
	delete(e.faults, keyOf(f))
}

// ActiveFaults lists the faults switched on, sorted by kind, target, aisle and
// port. A battery fault stays listed until cleared: it records that the charge
// was forced, the charge itself is the robot's own.
func (e *Engine) ActiveFaults() []Fault {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Fault, 0, len(e.faults))
	for _, f := range e.faults {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Fault) int {
		return cmpAll(strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.Target, b.Target), a.Aisle-b.Aisle, strings.Compare(a.Port, b.Port))
	})
	return out
}

func cmpAll(cs ...int) int {
	for _, c := range cs {
		if c != 0 {
			return c
		}
	}
	return 0
}

// ClockView is the simulated clock and the speed it runs at.
type ClockView struct {
	Now   time.Time
	Speed float64 // simulated seconds per wall-clock second (SIM_SPEED)
}

// Clock reports the simulated time and the configured speed.
func (e *Engine) Clock() ClockView {
	e.mu.Lock()
	defer e.mu.Unlock()
	return ClockView{Now: e.clock.Now(), Speed: e.speed}
}

// Configure gives the engine what only the composition root knows: the world
// file the simulation was built from (ResetWorld rebuilds from it) and SIM_SPEED
// (Clock reports it). It does not touch the running simulation.
func (e *Engine) Configure(w World, simSpeed float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.world, e.hasWorld, e.speed = w, true, simSpeed
}

// FaultChange is what switching one fault does, or did. A dry run and the real
// call return the same value but for Applied, so a caller can show the first and
// compare it with the second.
type FaultChange struct {
	Fault   Fault    // normalised: only the fields the kind uses
	Op      string   // "inject" (Active) or "clear"
	Applied bool     // false for a dry run
	Changed bool     // false when the fault is already in the requested state
	Before  string   // the target's state now
	After   string   // the target's state after the change
	Effects []string // what peers on the broker will see
}

// ApplyFault switches a fault on or off, or with dryRun reports what that would
// do and changes nothing (no state, no record, nothing published). It is the MCP
// path: the ground truth names the injection as manual, via mcp. It validates
// exactly like InjectFault. One difference to POST /faults, deliberate: clearing a
// ROBOT_BATTERY fault drops its record and leaves the state of charge alone,
// where the REST body would set the charge to its `value`.
func (e *Engine) ApplyFault(ctx context.Context, f Fault, dryRun bool) (FaultChange, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ch, err := e.previewLocked(f)
	if err != nil || dryRun {
		return ch, err
	}
	return e.commitLocked(ctx, ch, Source{Kind: SourceManual, Via: ViaMCP})
}

// commitLocked applies a previewed change: the same path for the MCP tools and
// for a scenario step, so both leave the same world and the same ground truth.
// The caller holds e.mu.
func (e *Engine) commitLocked(ctx context.Context, ch FaultChange, src Source) (FaultChange, error) {
	ch.Applied = true
	if ch.Fault.Kind == FaultRobotBattery && !ch.Fault.Active {
		e.recordLocked(ch.Fault, src)
		return ch, nil
	}
	err := e.injectLocked(ctx, ch.Fault)
	e.recordLocked(ch.Fault, src)
	return ch, err
}

// previewLocked validates f against the world, without changing it, and
// describes the change. The ASRS setters validate and mutate in one call, so
// they are called with the value the fault already has: a validation that
// writes nothing new. The caller holds e.mu.
func (e *Engine) previewLocked(f Fault) (FaultChange, error) {
	f = normalize(f)
	ch := FaultChange{Fault: f, Op: "inject"}
	if !f.Active {
		ch.Op = "clear"
	}
	_, on := e.faults[keyOf(f)]
	switch f.Kind {
	case FaultRobotBlocked, FaultRobotFieldViolation, FaultRobotDisconnect, FaultRobotBattery:
		return ch, e.previewRobotLocked(&ch, f, on)
	case FaultAsrsUnit:
		s, err := e.system(f.Target)
		if err != nil {
			return ch, err
		}
		if err := s.SetUnitFault(f.Aisle, on); err != nil {
			return ch, err
		}
		onOff(&ch, on, "unit not held", "unit held", []string{
			fmt.Sprintf("the unit of aisle %d of %s goes HELD at its next tick and reports it; its jobs wait", f.Aisle, f.Target),
			fmt.Sprintf("the unit of aisle %d of %s leaves HELD and resumes its jobs", f.Aisle, f.Target)})
	case FaultAsrsNoRead:
		s, err := e.system(f.Target)
		if err != nil {
			return ch, err
		}
		if err := s.SetNoRead(f.Port, on); err != nil {
			return ch, err
		}
		onOff(&ch, on, "reads containers", "no-read", []string{
			fmt.Sprintf("output port %s of %s reports each arrival without a containerId", f.Port, f.Target),
			fmt.Sprintf("output port %s of %s reports the containerId of each arrival again", f.Port, f.Target)})
	default:
		return ch, fmt.Errorf("%w %q", ErrUnknownFaultKind, f.Kind)
	}
	return ch, nil
}

// previewRobotLocked describes the robot kinds: the fault's target must be a
// robot of the world. The caller holds e.mu.
func (e *Engine) previewRobotLocked(ch *FaultChange, f Fault, on bool) error {
	switch f.Kind {
	case FaultRobotBlocked:
		if _, err := e.robot(f.Target); err != nil {
			return err
		}
		onOff(ch, on, "not blocked", "blocked", []string{
			fmt.Sprintf("robot %s stops and reports a CRITICAL ROBOT_BLOCKED error in its next VDA 5050 state", f.Target),
			fmt.Sprintf("robot %s resumes its order and the ROBOT_BLOCKED error leaves its VDA 5050 state", f.Target)})
	case FaultRobotFieldViolation:
		if _, err := e.robot(f.Target); err != nil {
			return err
		}
		onOff(ch, on, "no field violation", "field violation", []string{
			fmt.Sprintf("robot %s stops where it is and reports safetyState.fieldViolation true, with no errors[] entry, in its next VDA 5050 state", f.Target),
			fmt.Sprintf("robot %s resumes its order and reports safetyState.fieldViolation false in its next VDA 5050 state", f.Target)})
	case FaultRobotDisconnect:
		if _, err := e.robot(f.Target); err != nil {
			return err
		}
		onOff(ch, e.disconnected[f.Target], "connected", "disconnected", []string{
			fmt.Sprintf("robot %s publishes CONNECTION_BROKEN, then no state, and drops every order and instant action until cleared", f.Target),
			fmt.Sprintf("robot %s publishes ONLINE and its state again and accepts orders again", f.Target)})
	case FaultRobotBattery:
		r, err := e.robot(f.Target)
		if err != nil {
			return err
		}
		batteryChange(ch, r.Snapshot().StateOfCharge, on)
	default:
		return fmt.Errorf("%w %q", ErrUnknownFaultKind, f.Kind)
	}
	return nil
}

// onOff fills a two-state fault: was is whether the fault is on now; the
// effects are {on, off}.
func onOff(ch *FaultChange, was bool, offState, onState string, effects []string) {
	ch.Before, ch.After = offState, onState
	if was {
		ch.Before = onState
	}
	if !ch.Fault.Active {
		ch.After = offState
	}
	ch.Changed = ch.Before != ch.After
	if !ch.Changed {
		return
	}
	if ch.Fault.Active {
		ch.Effects = []string{effects[0]}
		return
	}
	ch.Effects = []string{effects[1]}
}

// batteryChange describes ROBOT_BATTERY: the fault forces the charge; clearing
// only drops the record.
func batteryChange(ch *FaultChange, soc float64, recorded bool) {
	f := ch.Fault
	if !f.Active {
		ch.Before = fmt.Sprintf("battery fault %s, stateOfCharge %g", recordedWord(recorded), soc)
		ch.After = fmt.Sprintf("no battery fault, stateOfCharge %g", soc)
		ch.Changed = recorded
		if recorded {
			ch.Effects = []string{fmt.Sprintf("the battery fault record of robot %s is dropped; its state of charge stays %g (it recharges through a startCharging action)", f.Target, soc)}
		}
		return
	}
	want := min(max(f.Value, 0), 100)
	ch.Before = fmt.Sprintf("stateOfCharge %g", soc)
	ch.After = fmt.Sprintf("stateOfCharge %g", want)
	ch.Changed = want != soc || !recorded
	if ch.Changed {
		e := fmt.Sprintf("robot %s state of charge becomes %g (was %g) in its next VDA 5050 state", f.Target, want, soc)
		if want <= 0 {
			e += "; at 0 it reports a FATAL BATTERY_EMPTY error"
		}
		ch.Effects = []string{e}
	}
}

func recordedWord(recorded bool) string {
	if recorded {
		return "recorded"
	}
	return "not recorded"
}

// ResetPlan is what ResetWorld does, or did.
type ResetPlan struct {
	Applied             bool
	Robots              int     // robots rebuilt from the world file
	Asrs                int     // AS/RS systems rebuilt from the world file
	FaultsCleared       []Fault // the active faults the reset drops
	RunsDiscarded       int     // scenario runs (and results) in the history, which the reset drops
	RunAborted          string  // the run in progress that the reset ends, if any
	ContainersDiscarded int     // containers in racks and on ports that are lost
	JobsDiscarded       int     // PLC jobs running or queued that are lost
}

// ResetWorld rebuilds every robot and AS/RS from the world file: positions,
// charge and orders back to the start, racks and ports empty, PLC jobs gone,
// every fault cleared. Simulated time is NOT reset (it never goes backwards and
// every published timestamp stays monotonic). The robots announce themselves
// again (ONLINE, factsheet, state). With dryRun it only reports the plan.
func (e *Engine) ResetWorld(ctx context.Context, dryRun bool) (ResetPlan, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.hasWorld {
		return ResetPlan{}, ErrNoWorld
	}
	plan := ResetPlan{Robots: len(e.world.Robots), Asrs: len(e.world.Asrs), FaultsCleared: []Fault{}, RunsDiscarded: len(e.scn.runs)}
	if e.scn.active != nil {
		plan.RunAborted = e.scn.active.id
	}
	for _, f := range e.faults {
		plan.FaultsCleared = append(plan.FaultsCleared, f)
	}
	slices.SortFunc(plan.FaultsCleared, func(a, b Fault) int {
		return cmpAll(strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.Target, b.Target), a.Aisle-b.Aisle, strings.Compare(a.Port, b.Port))
	})
	for _, id := range e.systemIDs {
		v := e.systems[id].Snapshot()
		plan.ContainersDiscarded += occupied(v.Slots) + occupied(v.Ports)
		for _, u := range v.Units {
			plan.JobsDiscarded += u.Queued
			if u.CurrentJob != "" {
				plan.JobsDiscarded++
			}
		}
	}
	if dryRun {
		return plan, nil
	}
	_, robots, systems, nodes, err := e.world.Build(e.clock.Now())
	if err != nil {
		return plan, err
	}
	e.robots, e.serials = map[string]*robot.Robot{}, nil
	e.systems, e.systemIDs = map[string]*asrs.System{}, nil
	e.portNodes = nodes
	for _, r := range robots {
		e.robots[r.Serial()] = r
		e.serials = append(e.serials, r.Serial())
	}
	for _, s := range systems {
		e.systems[s.ID()] = s
		e.systemIDs = append(e.systemIDs, s.ID())
	}
	slices.Sort(e.serials)
	slices.Sort(e.systemIDs)
	e.last, e.lastPub = map[string]robot.State{}, map[string]time.Time{}
	e.disconnected, e.faults, e.causes = map[string]bool{}, map[faultKey]Fault{}, map[faultKey]Cause{}
	e.dropRunsLocked()
	plan.Applied = true
	var errs []error
	for _, s := range e.serials {
		errs = append(errs, e.announce(ctx, s))
	}
	return plan, errors.Join(errs...)
}

func occupied(m map[string]string) int {
	n := 0
	for _, c := range m {
		if c != "" {
			n++
		}
	}
	return n
}
