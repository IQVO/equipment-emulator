// Package engine drives the simulation: it advances simulated time, ticks
// every robot and AS/RS, connects robot pick/drop to AS/RS ports, and
// publishes what changed through the output ports.
package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
	"github.com/IQVO/equipment-emulator/internal/domain/simclock"
)

var (
	ErrUnknownRobot = errors.New("unknown robot")
	ErrUnknownAsrs  = errors.New("unknown asrs")
	// ErrRobotDisconnected: the robot is fault-disconnected (ROBOT_DISCONNECT)
	// and drops every command, as a robot off the network would never see it.
	ErrRobotDisconnected = errors.New("robot is fault-disconnected")
	// ErrUnknownFaultKind: InjectFault got a kind it does not know.
	ErrUnknownFaultKind = errors.New("unknown fault kind")
)

type RobotPublisher interface {
	PublishState(ctx context.Context, s robot.State, at time.Time) error
	PublishConnection(ctx context.Context, manufacturer, serial, state string, at time.Time) error
	PublishFactsheet(ctx context.Context, f robot.Factsheet, at time.Time) error
}

type AsrsPublisher interface {
	PublishEvents(ctx context.Context, asrsID string, evs []asrs.Event, at time.Time) error
}

type PortNode struct{ AsrsID, PortID string }

type FaultKind string

const (
	FaultRobotBlocked    FaultKind = "ROBOT_BLOCKED"
	FaultRobotBattery    FaultKind = "ROBOT_BATTERY"
	FaultRobotDisconnect FaultKind = "ROBOT_DISCONNECT"
	FaultAsrsUnit        FaultKind = "ASRS_UNIT"
	FaultAsrsNoRead      FaultKind = "ASRS_NO_READ"
)

type Fault struct {
	Kind   FaultKind
	Target string // robot serial or asrs id
	Aisle  int
	Port   string
	Active bool
	Value  float64
}

// StateInterval is the longest a robot stays silent on its state topic, in
// simulated time: VDA 5050 v3 §6.6 says the state "shall be published when
// relevant events occur or at least every 30 seconds".
const StateInterval = 30 * time.Second

// Connection states, as VDA 5050 names them.
const (
	connOnline = "ONLINE"
	connBroken = "CONNECTION_BROKEN"
)

type Engine struct {
	mu           sync.Mutex
	clock        *simclock.Sim
	robots       map[string]*robot.Robot
	serials      []string
	systems      map[string]*asrs.System
	systemIDs    []string
	portNodes    map[string]PortNode
	rp           RobotPublisher
	ap           AsrsPublisher
	last         map[string]robot.State
	lastPub      map[string]time.Time // simulated time of each robot's last state publish
	disconnected map[string]bool
	faults       map[faultKey]Fault // the faults switched on through InjectFault / ApplyFault (faults.go)
	causes       map[faultKey]Cause // ground truth: when and by what each fault was last injected (causes.go)
	scn          scenarioState      // named scenario runs and their results (scenario_run.go)
	world        World              // what ResetWorld rebuilds from; set by Configure
	hasWorld     bool
	speed        float64 // SIM_SPEED, reported by Clock; set by Configure
}

func New(clock *simclock.Sim, robots []*robot.Robot, systems []*asrs.System, portNodes map[string]PortNode, rp RobotPublisher, ap AsrsPublisher) *Engine {
	e := &Engine{clock: clock, robots: map[string]*robot.Robot{}, systems: map[string]*asrs.System{},
		portNodes: portNodes, rp: rp, ap: ap, last: map[string]robot.State{}, lastPub: map[string]time.Time{}, disconnected: map[string]bool{},
		faults: map[faultKey]Fault{}, causes: map[faultKey]Cause{}}
	for _, r := range robots {
		e.robots[r.Serial()] = r
		e.serials = append(e.serials, r.Serial())
	}
	for _, s := range systems {
		e.systems[s.ID()] = s
		e.systemIDs = append(e.systemIDs, s.ID())
	}
	sort.Strings(e.serials)
	sort.Strings(e.systemIDs)
	return e
}

func (e *Engine) Now() time.Time { return e.clock.Now() }

// peripherals connects robot pick/drop at a port node to the AS/RS. Any other node is a station or a dock: always fine.
type peripherals struct{ e *Engine }

func (p peripherals) Pick(nodeID, loadID string) error {
	pn, ok := p.e.portNodes[nodeID]
	if !ok {
		return nil
	}
	return p.e.systems[pn.AsrsID].TakeFromPort(pn.PortID, loadID)
}

func (p peripherals) Drop(nodeID, loadID string) error {
	pn, ok := p.e.portNodes[nodeID]
	if !ok {
		return nil
	}
	return p.e.systems[pn.AsrsID].PlaceAtPort(pn.PortID, loadID)
}

// Announce publishes ONLINE, the factsheet and the state of every robot that is
// not fault-disconnected; a disconnected robot stays silent until reconnected.
func (e *Engine) Announce(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var errs []error
	for _, s := range e.serials {
		errs = append(errs, e.announce(ctx, s))
	}
	return errors.Join(errs...)
}

// AnnounceRobot is Announce for one robot (its MQTT client reconnected). The
// fault-disconnect guard applies: a fault-disconnected robot stays silent.
func (e *Engine) AnnounceRobot(ctx context.Context, serial string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.robot(serial); err != nil {
		return err
	}
	return e.announce(ctx, serial)
}

// announce publishes one robot's ONLINE, factsheet and state. The caller holds e.mu.
func (e *Engine) announce(ctx context.Context, serial string) error {
	if e.disconnected[serial] {
		return nil
	}
	now := e.clock.Now()
	r := e.robots[serial]
	return errors.Join(e.rp.PublishConnection(ctx, r.Snapshot().Manufacturer, serial, connOnline, now),
		e.rp.PublishFactsheet(ctx, r.Factsheet(), now), e.publishState(ctx, serial, true, now))
}

// publishState publishes a robot's state when forced, when it changed, or when
// StateInterval of simulated time passed since its last publish. The caller holds e.mu.
func (e *Engine) publishState(ctx context.Context, serial string, force bool, now time.Time) error {
	if e.disconnected[serial] {
		return nil
	}
	st := e.robots[serial].Snapshot()
	last, published := e.lastPub[serial]
	due := !published || now.Sub(last) >= StateInterval
	if !force && !due && reflect.DeepEqual(st, e.last[serial]) {
		return nil
	}
	e.last[serial], e.lastPub[serial] = st, now
	return e.rp.PublishState(ctx, st, now)
}

// Step advances the simulation by dt of simulated time. A scenario run is
// driven from here, by the simulated clock only: the steps that are due fire
// right after the clock moved (so a fault shows in this very tick), and the
// world is observed once the robots and AS/RS have ticked.
func (e *Engine) Step(ctx context.Context, dt time.Duration) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Advance(dt)
	e.runDueStepsLocked(ctx, now)
	var errs []error
	for _, s := range e.serials {
		e.robots[s].Tick(dt, peripherals{e})
		errs = append(errs, e.publishState(ctx, s, false, now))
	}
	arrivals := map[string][]asrs.Event{}
	for _, id := range e.systemIDs {
		if evs := e.systems[id].Tick(dt); len(evs) > 0 {
			arrivals[id] = evs
			errs = append(errs, e.ap.PublishEvents(ctx, id, evs, now))
		}
	}
	e.observeLocked(now, arrivals)
	return errors.Join(errs...)
}

func (e *Engine) robot(serial string) (*robot.Robot, error) {
	r, ok := e.robots[serial]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownRobot, serial)
	}
	return r, nil
}

func (e *Engine) system(id string) (*asrs.System, error) {
	s, ok := e.systems[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownAsrs, id)
	}
	return s, nil
}

// commandable returns the robot a command is for; a fault-disconnected robot
// drops it with ErrRobotDisconnected. The caller holds e.mu.
func (e *Engine) commandable(serial string) (*robot.Robot, error) {
	r, err := e.robot(serial)
	if err != nil {
		return nil, err
	}
	if e.disconnected[serial] {
		return nil, fmt.Errorf("%w: %s", ErrRobotDisconnected, serial)
	}
	return r, nil
}

// HandleOrder applies a VDA 5050 order and publishes the resulting state at once.
func (e *Engine) HandleOrder(ctx context.Context, serial string, o robot.Order) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.commandable(serial)
	if err != nil {
		if errors.Is(err, ErrRobotDisconnected) {
			e.noteOrderLocked(serial, o, err, e.clock.Now()) // the order reached the emulator; the robot never saw it
		}
		return err
	}
	accErr := r.AcceptOrder(o)
	e.noteOrderLocked(serial, o, accErr, e.clock.Now())
	return errors.Join(accErr, e.publishState(ctx, serial, true, e.clock.Now()))
}

// HandleInstantActions runs instant actions; stateRequest and factsheetRequest publish at once.
func (e *Engine) HandleInstantActions(ctx context.Context, serial string, as []robot.Action) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.commandable(serial)
	if err != nil {
		return err
	}
	now := e.clock.Now()
	var errs []error
	for _, a := range as {
		errs = append(errs, r.InstantAction(a))
		if a.Type == "factsheetRequest" {
			errs = append(errs, e.rp.PublishFactsheet(ctx, r.Factsheet(), now))
		}
	}
	errs = append(errs, e.publishState(ctx, serial, true, now))
	return errors.Join(errs...)
}

func (e *Engine) SubmitJob(asrsID string, j asrs.Job) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.system(asrsID)
	if err != nil {
		return err
	}
	return s.Submit(j)
}

func (e *Engine) CancelJob(asrsID, jobID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.system(asrsID)
	if err != nil {
		return err
	}
	return s.Cancel(jobID)
}

// UnitStates publishes every unit's state (the answer to a STATE_REQUEST).
func (e *Engine) UnitStates(ctx context.Context, asrsID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.system(asrsID)
	if err != nil {
		return err
	}
	return e.ap.PublishEvents(ctx, asrsID, s.UnitStates(), e.clock.Now())
}

func (e *Engine) Seed(asrsID string, p asrs.Position, containerID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.system(asrsID)
	if err != nil {
		return err
	}
	return s.Seed(p, containerID)
}

func (e *Engine) PlaceAtPort(asrsID, portID, containerID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.system(asrsID)
	if err != nil {
		return err
	}
	return s.PlaceAtPort(portID, containerID)
}

// InjectFault switches a fault on or off (the admin API's POST /faults). The
// fault is validated first (faults.go, previewLocked) so a refused fault leaves
// no record; an accepted one is recorded even when publishing its effect to
// the broker fails, because the world has changed.
func (e *Engine) InjectFault(ctx context.Context, f Fault) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.previewLocked(f); err != nil {
		return err
	}
	err := e.injectLocked(ctx, f)
	e.recordLocked(f, Source{Kind: SourceManual, Via: ViaAdminAPI})
	return err
}

// injectLocked changes the world for an already validated fault. The caller holds e.mu.
func (e *Engine) injectLocked(ctx context.Context, f Fault) error {
	now := e.clock.Now()
	switch f.Kind {
	case FaultRobotBlocked, FaultRobotBattery, FaultRobotDisconnect:
		r, err := e.robot(f.Target)
		if err != nil {
			return err
		}
		switch f.Kind {
		case FaultRobotBlocked:
			r.SetBlocked(f.Active)
		case FaultRobotBattery:
			r.SetStateOfCharge(f.Value)
		case FaultRobotDisconnect:
			man := r.Snapshot().Manufacturer
			if f.Active {
				e.disconnected[f.Target] = true
				return e.rp.PublishConnection(ctx, man, f.Target, connBroken, now)
			}
			delete(e.disconnected, f.Target)
			return errors.Join(e.rp.PublishConnection(ctx, man, f.Target, connOnline, now), e.publishState(ctx, f.Target, true, now))
		}
		return nil
	case FaultAsrsUnit, FaultAsrsNoRead:
		s, err := e.system(f.Target)
		if err != nil {
			return err
		}
		if f.Kind == FaultAsrsUnit {
			return s.SetUnitFault(f.Aisle, f.Active)
		}
		return s.SetNoRead(f.Port, f.Active)
	default:
		return fmt.Errorf("%w %q", ErrUnknownFaultKind, f.Kind)
	}
}
