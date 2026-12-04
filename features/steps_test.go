package features

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/cucumber/godog"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

type rec struct{ events []asrs.Event }

func (r *rec) PublishState(context.Context, robot.State, time.Time) error                 { return nil }
func (r *rec) PublishConnection(context.Context, string, string, string, time.Time) error { return nil }
func (r *rec) PublishFactsheet(context.Context, robot.Factsheet, time.Time) error         { return nil }
func (r *rec) PublishEvents(_ context.Context, _ string, evs []asrs.Event, _ time.Time) error {
	r.events = append(r.events, evs...)
	return nil
}

type world struct {
	spec engine.World
	eng  *engine.Engine
	rec  *rec
	ctx  context.Context
}

func (w *world) build() error {
	if w.eng != nil {
		return nil
	}
	clock, robots, systems, nodes, err := w.spec.Build(time.Date(2026, 11, 19, 8, 0, 0, 0, time.UTC))
	if err != nil {
		return err
	}
	w.rec = &rec{}
	w.eng = engine.New(clock, robots, systems, nodes, w.rec, w.rec)
	w.eng.Configure(w.spec, 1) // the scenarios of the world file
	return nil
}

func (w *world) aRobotAt(serial string, x float64) error {
	w.spec.Robots = append(w.spec.Robots, engine.RobotSpec{Manufacturer: "EMU", SerialNumber: serial, StartX: x, MapID: "S1", Speed: 1, ActionSeconds: 1})
	return nil
}

func (w *world) anOrder(id string, from, to float64) error {
	if err := w.build(); err != nil {
		return err
	}
	o := robot.Order{ID: id, Nodes: []robot.Node{
		{ID: "a", Released: true, Pos: robot.Position{X: from, MapID: "S1"}},
		{ID: "b", Seq: 2, Released: true, Pos: robot.Position{X: to, MapID: "S1"}},
	}, Edges: []robot.Edge{{ID: "e", Seq: 1, Released: true, StartNodeID: "a", EndNodeID: "b"}}}
	return w.eng.HandleOrder(w.ctx, w.spec.Robots[0].SerialNumber, o)
}

func (w *world) blocked(serial string, on bool) error {
	return w.eng.InjectFault(w.ctx, engine.Fault{Kind: engine.FaultRobotBlocked, Target: serial, Active: on})
}

func (w *world) fieldViolation(serial string, on bool) error {
	return w.eng.InjectFault(w.ctx, engine.Fault{Kind: engine.FaultRobotFieldViolation, Target: serial, Active: on})
}

func (w *world) secondsPass(n int) error {
	if err := w.build(); err != nil {
		return err
	}
	for i := 0; i < n*10; i++ {
		_ = w.eng.Step(w.ctx, 100*time.Millisecond)
	}
	return nil
}

func (w *world) robotState(serial string) (robot.State, error) {
	for _, s := range w.eng.Robots() {
		if s.SerialNumber == serial {
			return s, nil
		}
	}
	return robot.State{}, fmt.Errorf("no robot %s", serial)
}

func (w *world) robotAt(serial string, x float64) error {
	s, err := w.robotState(serial)
	if err != nil {
		return err
	}
	if math.Abs(s.Position.X-x) > 1e-6 {
		return fmt.Errorf("robot %s at x %v, want %v", serial, s.Position.X, x)
	}
	return nil
}

func (w *world) robotError(serial, typ string) error {
	s, err := w.robotState(serial)
	if err != nil {
		return err
	}
	for _, e := range s.Errors {
		if e.Type == typ {
			return nil
		}
	}
	return fmt.Errorf("errors = %+v", s.Errors)
}

// fieldViolationReported is the ADR 0009 contract: the flag is the only thing the robot reports.
func (w *world) fieldViolationReported(serial string, want bool) error {
	s, err := w.robotState(serial)
	if err != nil {
		return err
	}
	if s.FieldViolation != want || (want && len(s.Errors) != 0) {
		return fmt.Errorf("robot %s: fieldViolation %v (want %v), errors %+v", serial, s.FieldViolation, want, s.Errors)
	}
	return nil
}

func (w *world) anAsrs(id, container string, level, slot int) error {
	w.spec.Asrs = append(w.spec.Asrs, engine.AsrsSpec{ID: id, Aisles: 1, Levels: 4, Slots: 10, BaseSeconds: 5,
		Ports: []engine.PortSpec{{ID: "OUT1", Aisle: 1, Kind: "OUTPUT"}}})
	if err := w.build(); err != nil {
		return err
	}
	return w.eng.Seed(id, asrs.Position{Aisle: 1, Level: level, Slot: slot, Depth: 1}, container)
}

func (w *world) noRead(port string) error {
	return w.eng.InjectFault(w.ctx, engine.Fault{Kind: engine.FaultAsrsNoRead, Target: "ASRS1", Port: port, Active: true})
}

func (w *world) retrieve(job, container string, level, slot int, port string) error {
	return w.eng.SubmitJob("ASRS1", asrs.Job{ID: job, Kind: asrs.KindRetrieve, ContainerID: container, Port: port,
		From: asrs.Position{Aisle: 1, Level: level, Slot: slot, Depth: 1}})
}

func (w *world) aisleFault(aisle int, on bool) error {
	return w.eng.InjectFault(w.ctx, engine.Fault{Kind: engine.FaultAsrsUnit, Target: "ASRS1", Aisle: aisle, Active: on})
}

func (w *world) arrivalWithout(port string) error {
	for _, e := range w.rec.events {
		if e.Kind == asrs.EventPortArrival && e.PortID == port && e.ContainerID == "" {
			return nil
		}
	}
	return fmt.Errorf("events = %+v", w.rec.events)
}

func (w *world) jobDone(job string, want bool) error {
	done := false
	for _, e := range w.rec.events {
		if e.Kind == asrs.EventJobDone && e.JobID == job {
			done = true
		}
	}
	if done != want {
		return fmt.Errorf("job %s done = %v, want %v", job, done, want)
	}
	return nil
}

func (w *world) aScenario(name, serial string, blockAt, clearAt float64) error {
	step := func(at float64, kind string) engine.ScenarioStepSpec {
		return engine.ScenarioStepSpec{AtSimSeconds: &at, Kind: kind, FaultKind: "ROBOT_BLOCKED", Target: serial}
	}
	w.spec.Scenarios = append(w.spec.Scenarios, engine.ScenarioSpec{Name: name, Seed: 1,
		Steps: []engine.ScenarioStepSpec{step(blockAt, "inject_fault"), step(clearAt, "clear_fault")}})
	if w.eng != nil { // the world was built by an earlier step: it learns the scenario too
		w.eng.Configure(w.spec, 1)
	}
	return nil
}

// runScenario starts the scenario and lets n simulated seconds pass.
func (w *world) runScenario(name string, n int) error {
	if err := w.build(); err != nil {
		return err
	}
	if _, err := w.eng.RunScenario(name, false); err != nil {
		return err
	}
	return w.secondsPass(n)
}

func (w *world) runAgainIsRefused(name string) error {
	if _, err := w.eng.RunScenario(name, false); !errors.Is(err, engine.ErrScenarioRunning) {
		return fmt.Errorf("a second run: err = %v, want ErrScenarioRunning", err)
	}
	return nil
}

func (w *world) lastRun() (engine.RunResult, error) {
	runs := w.eng.ScenarioRuns()
	if len(runs) == 0 {
		return engine.RunResult{}, errors.New("no scenario run")
	}
	return w.eng.ScenarioResult(runs[0].ID)
}

func (w *world) runDoneAndPassed() error {
	r, err := w.lastRun()
	if err != nil {
		return err
	}
	if r.Status != engine.RunDone || r.Verdict == nil || !r.Verdict.Pass {
		return fmt.Errorf("run = %+v", r)
	}
	return nil
}

func (w *world) faultRecoveredAfter(seconds float64) error {
	r, err := w.lastRun()
	if err != nil {
		return err
	}
	if len(r.Faults) != 1 || !r.Faults[0].Recovered || r.Faults[0].TimeToRecoverySeconds != seconds {
		return fmt.Errorf("faults = %+v", r.Faults)
	}
	return nil
}

func (w *world) groundTruthNames(step int, scenario, serial string) error {
	r, err := w.lastRun()
	if err != nil {
		return err
	}
	for _, c := range w.eng.Causes(serial) {
		if c.Fault.Kind == engine.FaultRobotBlocked && c.Source.Kind == engine.SourceScenario && c.Source.Scenario == scenario &&
			c.Source.RunID == r.ID && c.Source.Step == step {
			return nil
		}
	}
	return fmt.Errorf("causes of %s = %+v", serial, w.eng.Causes(serial))
}

func initScenario(sc *godog.ScenarioContext) {
	w := &world{}
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = world{ctx: ctx}
		return ctx, nil
	})
	sc.Step(`^a robot "([^"]*)" at x (\d+)$`, w.aRobotAt)
	sc.Step(`^an order "([^"]*)" from x (\d+) to x (\d+)$`, w.anOrder)
	sc.Step(`^robot "([^"]*)" is blocked$`, func(s string) error { return w.blocked(s, true) })
	sc.Step(`^robot "([^"]*)" is unblocked$`, func(s string) error { return w.blocked(s, false) })
	sc.Step(`^robot "([^"]*)" is violating its protective field$`, func(s string) error { return w.fieldViolation(s, true) })
	sc.Step(`^robot "([^"]*)" leaves the protective field$`, func(s string) error { return w.fieldViolation(s, false) })
	sc.Step(`^robot "([^"]*)" reports a field violation and no error$`, func(s string) error { return w.fieldViolationReported(s, true) })
	sc.Step(`^robot "([^"]*)" reports no field violation$`, func(s string) error { return w.fieldViolationReported(s, false) })
	sc.Step(`^(\d+) seconds pass$`, w.secondsPass)
	sc.Step(`^robot "([^"]*)" is at x (\d+)$`, w.robotAt)
	sc.Step(`^robot "([^"]*)" reports error "([^"]*)"$`, w.robotError)
	sc.Step(`^an AS/RS "([^"]*)" with container "([^"]*)" at level (\d+) slot (\d+)$`, w.anAsrs)
	sc.Step(`^a no-read at port "([^"]*)"$`, w.noRead)
	sc.Step(`^job "([^"]*)" retrieves "([^"]*)" from level (\d+) slot (\d+) to port "([^"]*)"$`, w.retrieve)
	sc.Step(`^aisle (\d+) faults$`, func(a int) error { return w.aisleFault(a, true) })
	sc.Step(`^aisle (\d+) recovers$`, func(a int) error { return w.aisleFault(a, false) })
	sc.Step(`^the AS/RS reports a port arrival at "([^"]*)" without a container$`, w.arrivalWithout)
	sc.Step(`^job "([^"]*)" is not done$`, func(j string) error { return w.jobDone(j, false) })
	sc.Step(`^job "([^"]*)" is done$`, func(j string) error { return w.jobDone(j, true) })
	sc.Step(`^a scenario "([^"]*)" that blocks "([^"]*)" at (\d+) seconds and clears it at (\d+) seconds$`,
		func(name, serial string, blockAt, clearAt int) error {
			return w.aScenario(name, serial, float64(blockAt), float64(clearAt))
		})
	sc.Step(`^scenario "([^"]*)" is run and (\d+) seconds pass$`, w.runScenario)
	sc.Step(`^the scenario run is done and passed$`, w.runDoneAndPassed)
	sc.Step(`^the blocked fault recovered (\d+) seconds after it was injected$`, func(n int) error { return w.faultRecoveredAfter(float64(n)) })
	sc.Step(`^the ground truth names step (\d+) of scenario "([^"]*)" as the cause of the block of "([^"]*)"$`, w.groundTruthNames)
	sc.Step(`^running scenario "([^"]*)" again is refused as already running$`, w.runAgainIsRefused)
}

func TestFeatures(t *testing.T) {
	s := godog.TestSuite{ScenarioInitializer: initScenario, Options: &godog.Options{Format: "pretty", Paths: []string{"."}, TestingT: t, Strict: true}}
	if s.Run() != 0 {
		t.Fatal("feature scenarios failed")
	}
}
