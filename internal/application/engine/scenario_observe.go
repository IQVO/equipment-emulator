package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// --- watching a run: called by Step after the tick -----------------------------

// observeLocked looks at the world after a tick: it records the state
// transitions, follows each injected fault to its effect and its recovery, and
// ends the run once everything it watches is settled.
func (e *Engine) observeLocked(now time.Time, events map[string][]asrs.Event) {
	run := e.scn.active
	if run == nil {
		return
	}
	e.observeTransitions(run, now)
	for _, t := range run.tracks {
		e.observeTrack(run, t, now, events)
	}
	if run.next < len(run.sc.Steps) {
		return
	}
	settled := now.Sub(run.lastStepAt) >= secs(run.sc.SettleSeconds)
	if settled || run.resolved() {
		run.status, run.finished = RunDone, now
		run.verdict = run.judge()
		e.scn.active = nil
	}
}

func (e *Engine) observeTransitions(run *scenarioRun, now time.Time) {
	labels := e.labelsLocked()
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if run.labels[k] == labels[k] {
			continue
		}
		if len(run.transitions) >= MaxObservations {
			run.truncated = true
		} else {
			subject, id, _ := strings.Cut(k, "|")
			run.transitions = append(run.transitions, Transition{At: now, AtSeconds: now.Sub(run.started).Seconds(),
				Subject: subject, ID: id, From: run.labels[k], To: labels[k]})
		}
		run.labels[k] = labels[k]
	}
}

// labelFieldViolation is robotLabel of a robot whose protective field is violated.
const labelFieldViolation = "SAFETY:FIELD_VIOLATION"

// labelsLocked names the state every robot and AS/RS unit is in, keyed
// "<subject>|<id>".
func (e *Engine) labelsLocked() map[string]string {
	out := map[string]string{}
	for _, s := range e.serials {
		out[SubjectRobot+"|"+s] = robotLabel(e.robots[s].Snapshot(), e.disconnected[s])
	}
	for _, id := range e.systemIDs {
		for _, u := range e.systems[id].Snapshot().Units {
			out[SubjectAsrsUnit+"|"+id+"/"+u.ID] = string(u.State)
		}
	}
	return out
}

// robotLabel is the one word for what a robot is doing: cut off from the broker,
// reporting an error (which ones), held by a protective-field violation, charging,
// driving, standing with work still released, or idle. The violation is named
// after the VDA 5050 object that carries it (safetyState.fieldViolation): it is
// not an error, so it never goes under ERROR:, and a robot that also reports an
// error keeps that label (ADR 0009).
func robotLabel(s robot.State, disconnected bool) string {
	switch {
	case disconnected:
		return "DISCONNECTED"
	case len(s.Errors) > 0:
		types := map[string]bool{}
		for _, e := range s.Errors {
			types[e.Type] = true
		}
		names := make([]string, 0, len(types))
		for t := range types {
			names = append(names, t)
		}
		sort.Strings(names)
		return "ERROR:" + strings.Join(names, ",")
	case s.FieldViolation:
		return labelFieldViolation
	case s.Charging:
		return "CHARGING"
	case s.Driving:
		return "DRIVING"
	case hasReleasedWork(s):
		return "WORKING"
	}
	return "IDLE"
}

func hasReleasedWork(s robot.State) bool {
	return slices.ContainsFunc(s.NodeStates, func(n robot.NodeState) bool { return n.Released })
}

func hasError(s robot.State, errType string) bool {
	return slices.ContainsFunc(s.Errors, func(e robot.Error) bool { return e.Type == errType })
}

// observeTrack reads, from the world as it is now, whether the fault shows and
// whether the world has recovered from it.
func (e *Engine) observeTrack(run *scenarioRun, t *faultTrack, now time.Time, events map[string][]asrs.Event) {
	shows, normal := e.faultReading(t.Fault, events)
	at := now.Sub(run.started).Seconds()
	if !t.EffectObserved && shows && !t.Cleared {
		t.EffectObserved, t.EffectObservedAt, t.EffectObservedAtSeconds = true, now, at
	}
	if t.Recovered || !e.recovered(t, normal) {
		return
	}
	t.Recovered, t.RecoveredAt, t.RecoveredAtSeconds = true, now, at
	t.TimeToRecoverySeconds = now.Sub(t.InjectedAt).Seconds()
	if t.Cleared {
		t.RecoveryLagSeconds = max(0, now.Sub(t.ClearedAt).Seconds())
	}
}

// recovered says whether the world is back to normal after the fault: what the
// kind disturbs reads normal again and, where the emulator itself ends the fault,
// it was cleared. A blocked or field-violated robot that was driving must be
// driving again (or have nothing released left to do); a battery fault ends only
// when the system under test recharges the robot, whether or not the scenario
// cleared the record.
func (e *Engine) recovered(t *faultTrack, normal bool) bool {
	switch t.Fault.Kind {
	case FaultRobotBlocked, FaultRobotFieldViolation:
		s := e.robots[t.Fault.Target].Snapshot()
		return t.Cleared && normal && (!t.hadWork || s.Driving || !hasReleasedWork(s))
	case FaultRobotBattery:
		return t.EffectObserved && normal
	case FaultAsrsNoRead:
		return t.Cleared
	}
	return t.Cleared && normal
}

// faultReading says, from this tick, whether the fault's effect is showing and
// whether the state it disturbs is back to normal.
func (e *Engine) faultReading(f Fault, events map[string][]asrs.Event) (shows, normal bool) {
	switch f.Kind {
	case FaultRobotBlocked:
		blocked := hasError(e.robots[f.Target].Snapshot(), robot.ErrRobotBlocked)
		return blocked, !blocked
	case FaultRobotFieldViolation:
		violated := e.robots[f.Target].Snapshot().FieldViolation
		return violated, !violated
	case FaultRobotDisconnect:
		d := e.disconnected[f.Target]
		return d, !d
	case FaultRobotBattery:
		low := e.robots[f.Target].Snapshot().StateOfCharge <= f.Value
		return low, !low
	case FaultAsrsUnit:
		held := false
		for _, u := range e.systems[f.Target].Snapshot().Units {
			if u.ID == fmt.Sprintf("A%d", f.Aisle) {
				held = u.State == asrs.UnitHeld
			}
		}
		return held, !held
	case FaultAsrsNoRead:
		for _, ev := range events[f.Target] {
			if ev.Kind == asrs.EventPortArrival && ev.PortID == f.Port && ev.ContainerID == "" {
				return true, false
			}
		}
	}
	return false, true
}

// resolved: nothing is left to wait for. A fault that was cleared must have
// recovered; one that was left on needs only its effect seen (or none to read).
func (r *scenarioRun) resolved() bool {
	for _, t := range r.tracks {
		if t.Recovered || (!t.Cleared && (!t.EffectRequired || t.EffectObserved)) {
			continue
		}
		return false
	}
	return true
}

// judge is the verdict, from the observations only.
func (r *scenarioRun) judge() *Verdict {
	var reasons []string
	for _, s := range r.steps {
		switch {
		case !s.Executed:
			reasons = append(reasons, fmt.Sprintf("step %d did not run", s.Step.Step))
		case s.Error != "":
			reasons = append(reasons, fmt.Sprintf("step %d (%s %s) failed: %s", s.Step.Step, s.Step.Op, describe(s.Step.Fault), s.Error))
		}
	}
	for _, t := range r.tracks {
		if t.EffectRequired && !t.EffectObserved {
			reasons = append(reasons, fmt.Sprintf("%s was injected at step %d but its effect was never seen in the emulator's state", describe(t.Fault), t.InjectedBy.Step))
		}
		if t.Cleared && !t.Recovered {
			reasons = append(reasons, fmt.Sprintf("%s did not recover within the run (%v s after the last step)", describe(t.Fault), r.sc.SettleSeconds))
		}
	}
	return &Verdict{Pass: len(reasons) == 0, Reasons: reasons}
}

func describe(f Fault) string {
	s := fmt.Sprintf("%s on %s", f.Kind, f.Target)
	switch f.Kind {
	case FaultAsrsUnit:
		s += fmt.Sprintf(" aisle %d", f.Aisle)
	case FaultAsrsNoRead:
		s += " port " + f.Port
	}
	return s
}
