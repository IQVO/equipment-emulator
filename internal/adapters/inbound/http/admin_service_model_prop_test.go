package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// The application-layer model: the admin API (the real router with its Idempotency-Key
// middleware) over the real engine and domain, with in-memory recording publishers in place of
// MQTT. The emulator has no Kafka and no CloudEvents (CLAUDE.md rule 8): what peers see is what
// the engine publishes through its two output ports, so the published messages are the events
// whose type, subject and count the model predicts.

// svcRecorder is the in-memory adapter of both output ports; each message is one line.
type svcRecorder struct{ log []string }

func (r *svcRecorder) PublishState(_ context.Context, s robot.State, _ time.Time) error {
	r.log = append(r.log, "state "+s.SerialNumber+" "+robotLine(s.StateOfCharge, s.FieldViolation, errorTypes(s.Errors)))
	return nil
}

func (r *svcRecorder) PublishConnection(_ context.Context, _, serial, state string, _ time.Time) error {
	r.log = append(r.log, "connection "+serial+" "+state)
	return nil
}

func (r *svcRecorder) PublishFactsheet(_ context.Context, f robot.Factsheet, _ time.Time) error {
	r.log = append(r.log, "factsheet "+f.SerialNumber)
	return nil
}

func (r *svcRecorder) PublishEvents(_ context.Context, id string, evs []asrs.Event, _ time.Time) error {
	for _, ev := range evs {
		r.log = append(r.log, fmt.Sprintf("asrs %s %s %s %s", id, ev.Kind, ev.UnitID, ev.State))
	}
	return nil
}

func errorTypes(es []robot.Error) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.Type)
	}
	return out
}

func robotLine(soc float64, fv bool, errs []string) string {
	return fmt.Sprintf("soc=%g fv=%v errors=%v", soc, fv, errs)
}

var (
	svcRobots = []string{"R1", "R2"}
	svcPorts  = map[string]asrs.PortKind{"IN1": asrs.PortInput, "OUT1": asrs.PortOutput, "IN2": asrs.PortInput}
)

const (
	svcLevels, svcSlots, svcAisles = 1, 2, 2
	svcStart                       = 1000 // seconds after the epoch of the world's start
)

func svcWorld() engine.World {
	return engine.World{
		Robots: []engine.RobotSpec{{Manufacturer: "EMU", SerialNumber: "R2", MapID: "M", Speed: 1, ActionSeconds: 1},
			{Manufacturer: "EMU", SerialNumber: "R1", MapID: "M", Speed: 1, ActionSeconds: 1}},
		Asrs: []engine.AsrsSpec{{ID: "ASRS1", Aisles: svcAisles, Levels: svcLevels, Slots: svcSlots, BaseSeconds: 1, Ports: []engine.PortSpec{
			{ID: "IN1", Aisle: 1, Kind: "INPUT", NodeID: "in1"}, {ID: "OUT1", Aisle: 1, Kind: "OUTPUT", NodeID: "out1"},
			{ID: "IN2", Aisle: 2, Kind: "INPUT", NodeID: "in2"}}}},
	}
}

// svcRobot is the model of one robot as the admin API and its state messages show it.
type svcRobot struct {
	blocked, fv, disconnected bool
	soc                       float64
	published                 bool
	lastLine                  string
	lastAt                    time.Duration
}

func (r *svcRobot) errs() []string {
	out := []string{}
	if r.blocked {
		out = append(out, robot.ErrRobotBlocked)
	}
	if r.soc <= 0 {
		out = append(out, robot.ErrBatteryEmpty)
	}
	return out
}

func (r *svcRobot) line() string { return robotLine(r.soc, r.fv, r.errs()) }

// svcAnswer is a keyed answer the middleware keeps: the request it answered and what it said.
type svcAnswer struct {
	path, body string
	status     int
	raw        []byte
}

type svcRequest struct{ path, body, key string }

// svcModel is the whole model: rack and ports, robots, unit faults and no-reads, the active fault
// records, the simulated clock, the kept Idempotency-Key answers and the expected message log.
type svcModel struct {
	rack     map[string]string
	ports    map[string]string
	robots   map[string]*svcRobot
	unitHeld map[int]bool
	unitSaid map[int]asrs.UnitState
	noRead   map[string]bool
	faults   map[string]engine.Fault
	clock    time.Duration
	answers  map[string]svcAnswer
	log      []string
}

type svcHarness struct {
	e    *engine.Engine
	rec  *svcRecorder
	h    http.Handler
	m    *svcModel
	cov  *svcCoverage
	ids  int
	last *svcRequest
}

func newSvcHarness(t *rapid.T, cov *svcCoverage) *svcHarness {
	clock, robots, systems, nodes, err := svcWorld().Build(time.Unix(svcStart, 0).UTC())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	rec := &svcRecorder{}
	e := engine.New(clock, robots, systems, nodes, rec, rec)
	m := &svcModel{rack: map[string]string{}, ports: map[string]string{"IN1": "", "OUT1": "", "IN2": ""},
		robots: map[string]*svcRobot{}, unitHeld: map[int]bool{}, unitSaid: map[int]asrs.UnitState{1: asrs.UnitIdle, 2: asrs.UnitIdle},
		noRead: map[string]bool{}, faults: map[string]engine.Fault{}, answers: map[string]svcAnswer{}}
	for _, s := range svcRobots {
		m.robots[s] = &svcRobot{soc: 100}
	}
	return &svcHarness{e: e, rec: rec, h: NewRouter(e, func() bool { return true }, quietLogger(), "equipment-emulator"), m: m, cov: cov}
}

// svcOutcome is the model's prediction for one command: the status, the problem slug ("" for a
// 204) and what the command does to the model when it runs.
type svcOutcome struct {
	status int
	slug   string
	apply  func()
}

// The replay class of each problem slug, from docs/idempotency-replay-classes.md: an occupied port
// or position can free up, so it is RETRYABLE; everything else the admin API refuses is FINAL.
var svcRetryable = map[string]bool{"port-occupied": true, "position-occupied": true}

func (o svcOutcome) stored() bool { return o.status < 500 && !svcRetryable[o.slug] }

func refused(status int, slug string) svcOutcome { return svcOutcome{status: status, slug: slug} }

func (h *svcHarness) fresh(prefix string) string {
	h.ids++
	return fmt.Sprintf("%s%d", prefix, h.ids)
}

// key draws the Idempotency-Key of a new request: none, or one never used.
func (h *svcHarness) key(t *rapid.T) string {
	if rapid.IntRange(0, 3).Draw(t, "unkeyed") == 0 {
		return ""
	}
	return h.fresh("key-")
}

func svcPosJSON(aisle, level, slot, depth int) string {
	return fmt.Sprintf(`{"aisle":%d,"level":%d,"slot":%d,"depth":%d}`, aisle, level, slot, depth)
}

func (h *svcHarness) seed(t *rapid.T) {
	id := rapid.SampledFrom([]string{"ASRS1", "ASRS1", "ASRS1", "NOPE"}).Draw(t, "seedAsrs")
	a := rapid.SampledFrom([]int{1, 1, 2, 2, 2, 2, 0, svcAisles + 1}).Draw(t, "aisle")
	l := rapid.SampledFrom([]int{1, 1, 1, svcLevels + 1}).Draw(t, "level")
	s, d := rapid.IntRange(1, svcSlots).Draw(t, "slot"), rapid.SampledFrom([]int{1, 1, 1, 2}).Draw(t, "depth")
	c := rapid.SampledFrom([]string{h.fresh("C"), h.fresh("C"), ""}).Draw(t, "container")
	body := fmt.Sprintf(`{"position":%s,"containerId":%q}`, svcPosJSON(a, l, s, d), c)
	pos := positionJSON{Aisle: a, Level: l, Slot: s, Depth: d}
	h.send(t, "seed", svcRequest{path: "/asrs/" + id + "/seeds", body: body, key: h.key(t)}, func() svcOutcome { return h.predictSeedOf(id, pos, c) })
}

func (h *svcHarness) place(t *rapid.T) {
	id := rapid.SampledFrom([]string{"ASRS1", "ASRS1", "ASRS1", "NOPE"}).Draw(t, "placeAsrs")
	port := rapid.SampledFrom([]string{"IN1", "IN1", "IN2", "IN2", "OUT1", "NOPE"}).Draw(t, "port")
	c := rapid.SampledFrom([]string{h.fresh("C"), h.fresh("C"), ""}).Draw(t, "container")
	h.send(t, "place", svcRequest{path: "/asrs/" + id + "/ports/" + port + "/container", body: fmt.Sprintf(`{"containerId":%q}`, c), key: h.key(t)},
		func() svcOutcome { return h.predictPlaceOf(id, port, c) })
}

func (h *svcHarness) fault(t *rapid.T) {
	f := engine.Fault{
		Kind: rapid.SampledFrom([]engine.FaultKind{engine.FaultRobotBlocked, engine.FaultRobotFieldViolation, engine.FaultRobotBattery,
			engine.FaultRobotDisconnect, engine.FaultRobotDisconnect, engine.FaultAsrsUnit, engine.FaultAsrsUnit, engine.FaultAsrsUnit,
			engine.FaultAsrsNoRead, "BOGUS"}).Draw(t, "kind"),
		Aisle:  rapid.SampledFrom([]int{1, 2, 1, 2, 0, svcAisles + 1}).Draw(t, "faultAisle"),
		Port:   rapid.SampledFrom([]string{"OUT1", "OUT1", "IN1", "NOPE"}).Draw(t, "faultPort"),
		Active: rapid.Bool().Draw(t, "active"),
		Value:  float64(rapid.SampledFrom([]int{-5, 0, 1, 50, 100, 120}).Draw(t, "value")),
	}
	targets := append([]string{"NOPE"}, svcRobots...)
	if strings.HasPrefix(string(f.Kind), "ASRS") {
		targets = []string{"ASRS1", "ASRS1", "ASRS1", "NOPE"}
	}
	f.Target = rapid.SampledFrom(targets).Draw(t, "target")
	body := fmt.Sprintf(`{"kind":%q,"target":%q,"aisle":%d,"port":%q,"active":%v,"value":%g}`, f.Kind, f.Target, f.Aisle, f.Port, f.Active, f.Value)
	h.send(t, "fault", svcRequest{path: "/faults", body: body, key: h.key(t)}, func() svcOutcome { return h.predictFault(f) })
}

func (h *svcHarness) predictFault(f engine.Fault) svcOutcome {
	switch f.Kind {
	case engine.FaultRobotBlocked, engine.FaultRobotFieldViolation, engine.FaultRobotBattery, engine.FaultRobotDisconnect:
		r, ok := h.m.robots[f.Target]
		if !ok {
			return refused(http.StatusNotFound, "robot-not-found")
		}
		return svcOutcome{status: http.StatusNoContent, apply: func() { h.applyRobotFault(r, f) }}
	case engine.FaultAsrsUnit, engine.FaultAsrsNoRead:
		switch {
		case f.Target != "ASRS1":
			return refused(http.StatusNotFound, "asrs-not-found")
		case f.Kind == engine.FaultAsrsUnit && (f.Aisle < 1 || f.Aisle > svcAisles):
			return refused(http.StatusConflict, "invalid-position")
		case f.Kind == engine.FaultAsrsNoRead && svcPorts[f.Port] == "":
			return refused(http.StatusConflict, "unknown-port")
		case f.Kind == engine.FaultAsrsNoRead && svcPorts[f.Port] != asrs.PortOutput:
			return refused(http.StatusConflict, "wrong-port-kind")
		}
		return svcOutcome{status: http.StatusNoContent, apply: func() {
			if f.Kind == engine.FaultAsrsUnit {
				h.m.unitHeld[f.Aisle] = f.Active
				h.record(engine.Fault{Kind: f.Kind, Target: f.Target, Aisle: f.Aisle, Active: f.Active})
				return
			}
			h.m.noRead[f.Port] = f.Active
			h.record(engine.Fault{Kind: f.Kind, Target: f.Target, Port: f.Port, Active: f.Active})
		}}
	}
	return refused(http.StatusUnprocessableEntity, "unknown-fault-kind")
}

// applyRobotFault: blocked and field violation switch a flag; a battery fault sets the charge to
// the value, clamped, also when it clears the record (the REST body always carries `value`);
// a disconnect publishes CONNECTION_BROKEN, and its clearing ONLINE plus a state at once.
func (h *svcHarness) applyRobotFault(r *svcRobot, f engine.Fault) {
	rec := engine.Fault{Kind: f.Kind, Target: f.Target, Active: f.Active}
	switch f.Kind {
	case engine.FaultRobotBlocked:
		r.blocked = f.Active
	case engine.FaultRobotFieldViolation:
		r.fv = f.Active
	case engine.FaultRobotBattery:
		r.soc = math.Max(0, math.Min(100, f.Value))
		rec.Value = f.Value
	case engine.FaultRobotDisconnect:
		if f.Active {
			r.disconnected = true
			h.m.log = append(h.m.log, "connection "+f.Target+" CONNECTION_BROKEN")
			h.cov.hit("published:broken")
			break
		}
		r.disconnected = false
		h.m.log = append(h.m.log, "connection "+f.Target+" ONLINE")
		h.publishState(f.Target, true)
		h.cov.hit("published:online")
	}
	h.record(rec)
}

func (h *svcHarness) record(f engine.Fault) {
	k := fmt.Sprintf("%s|%s|%d|%s", f.Kind, f.Target, f.Aisle, f.Port)
	if f.Active {
		h.m.faults[k] = f
		return
	}
	delete(h.m.faults, k)
}

// publishState is the model of the state publishing rule: never while disconnected; else when
// forced, never published, StateInterval or more since the last one, or the state changed.
func (h *svcHarness) publishState(serial string, force bool) {
	r := h.m.robots[serial]
	if r.disconnected {
		return
	}
	due := !r.published || h.m.clock-r.lastAt >= engine.StateInterval
	if !force && !due && r.line() == r.lastLine {
		h.cov.hit("state:unchanged-kept")
		return
	}
	r.published, r.lastLine, r.lastAt = true, r.line(), h.m.clock
	h.m.log = append(h.m.log, "state "+serial+" "+r.line())
}

// send runs one request and checks its answer against the model. A key whose answer is kept is
// replayed byte for byte (and nothing runs); any other request runs as the model predicts.
func (h *svcHarness) send(t *rapid.T, name string, req svcRequest, predict func() svcOutcome) {
	h.last = &req
	if prev, kept := h.m.answers[req.key]; req.key != "" && kept {
		h.expectReplay(t, req, prev)
		return
	}
	o := predict()
	rec := post(h.h, req.path, req.body, req.key)
	if rec.Code != o.status || rec.Header().Get(IdempotencyReplayedHeader) != "" {
		t.Fatalf("%s %s %s: %d (replayed %q) %s, the model says %d %s", name, req.path, req.body, rec.Code,
			rec.Header().Get(IdempotencyReplayedHeader), rec.Body.String(), o.status, o.slug)
	}
	if o.slug != "" {
		var p problemBody
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code != o.slug || p.Status != o.status {
			t.Fatalf("%s: problem %s, the model says %s (%v)", name, rec.Body.String(), o.slug, err)
		}
		h.cov.hit("refused:" + name + ":" + o.slug)
	} else {
		h.cov.hit("ok:" + name)
	}
	if o.apply != nil {
		o.apply()
	}
	if req.key != "" && o.stored() {
		h.m.answers[req.key] = svcAnswer{path: req.path, body: req.body, status: rec.Code, raw: bytes.Clone(rec.Body.Bytes())}
	}
	h.checkLog(t, name)
	if req.key != "" && !o.stored() {
		h.expectReleased(t, name, req, rec.Code, rec.Body.Bytes())
	}
}

// expectReleased: a RETRYABLE refusal kept nothing under its key, so the very same request runs
// again at once (it is not replayed) and, as nothing changed, is refused the same way.
func (h *svcHarness) expectReleased(t *rapid.T, name string, req svcRequest, status int, body []byte) {
	again := post(h.h, req.path, req.body, req.key)
	if again.Code != status || !bytes.Equal(again.Body.Bytes(), body) || again.Header().Get(IdempotencyReplayedHeader) != "" {
		t.Fatalf("%s %s %s again under the released key %s: %d (replayed %q) %s, want %d %s run again", name, req.path, req.body,
			req.key, again.Code, again.Header().Get(IdempotencyReplayedHeader), again.Body.String(), status, body)
	}
	h.cov.hit("key-released:" + svcSlugOf(body))
	h.checkLog(t, name+" again")
}

func svcSlugOf(body []byte) string {
	var p problemBody
	_ = json.Unmarshal(body, &p)
	return p.Code
}

// expectReplay: the same request under a kept key gets the kept answer, marked replayed; another
// request under it is idempotency-key-reused. Neither runs anything, so nothing is published.
func (h *svcHarness) expectReplay(t *rapid.T, req svcRequest, prev svcAnswer) {
	rec := post(h.h, req.path, req.body, req.key)
	if prev.path != req.path || prev.body != req.body {
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"idempotency-key-reused"`) {
			t.Fatalf("key %s reused for %s %s: %d %s", req.key, req.path, req.body, rec.Code, rec.Body.String())
		}
		h.cov.hit("key-reused")
	} else {
		if rec.Code != prev.status || !bytes.Equal(rec.Body.Bytes(), prev.raw) || rec.Header().Get(IdempotencyReplayedHeader) != "true" {
			t.Fatalf("replay of %s %s: %d %q (replayed %q), kept %d %q", req.path, req.body, rec.Code, rec.Body.String(),
				rec.Header().Get(IdempotencyReplayedHeader), prev.status, prev.raw)
		}
		h.cov.hit(fmt.Sprintf("replayed:%d", prev.status))
	}
	h.checkLog(t, "replay")
}

// retry sends the previous request again with the same key and body.
func (h *svcHarness) retry(t *rapid.T) {
	if h.last == nil || h.last.key == "" {
		h.cov.hit("retry:nothing-keyed")
		return
	}
	req := *h.last
	if _, kept := h.m.answers[req.key]; kept {
		h.send(t, "retry", req, nil)
		return
	}
	h.cov.hit("retry:released-key-runs-again")
	h.resend(t, req)
}

// reuse sends another request (the previous body with a space more) under the previous key.
func (h *svcHarness) reuse(t *rapid.T) {
	if h.last == nil || h.last.key == "" {
		h.cov.hit("reuse:nothing-keyed")
		return
	}
	req := *h.last
	req.body += " "
	if _, kept := h.m.answers[req.key]; kept {
		h.send(t, "reuse", req, nil)
		return
	}
	h.resend(t, req)
}

// resend runs a request whose key is free again, through the predictor of its route.
func (h *svcHarness) resend(t *rapid.T, req svcRequest) {
	name, predict := h.route(req)
	h.send(t, name, req, predict)
}

func (h *svcHarness) route(req svcRequest) (string, func() svcOutcome) {
	switch {
	case req.path == "/faults":
		var f faultJSON
		_ = json.Unmarshal([]byte(req.body), &f)
		return "fault", func() svcOutcome {
			return h.predictFault(engine.Fault{Kind: engine.FaultKind(f.Kind), Target: f.Target, Aisle: f.Aisle, Port: f.Port, Active: f.Active, Value: f.Value})
		}
	case strings.HasSuffix(req.path, "/seeds"):
		var b struct {
			Position    positionJSON `json:"position"`
			ContainerID string       `json:"containerId"`
		}
		_ = json.Unmarshal([]byte(req.body), &b)
		id := strings.Split(req.path, "/")[2]
		return "seed", func() svcOutcome { return h.predictSeedOf(id, b.Position, b.ContainerID) }
	}
	var b struct {
		ContainerID string `json:"containerId"`
	}
	_ = json.Unmarshal([]byte(req.body), &b)
	parts := strings.Split(req.path, "/")
	return "place", func() svcOutcome { return h.predictPlaceOf(parts[2], parts[4], b.ContainerID) }
}

func (h *svcHarness) predictSeedOf(id string, p positionJSON, c string) svcOutcome {
	pos := asrs.Position{Aisle: p.Aisle, Level: p.Level, Slot: p.Slot, Depth: p.Depth}.String()
	switch {
	case c == "":
		return refused(http.StatusBadRequest, "bad-request")
	case id != "ASRS1":
		return refused(http.StatusNotFound, "asrs-not-found")
	case p.Aisle < 1 || p.Aisle > svcAisles || p.Level > svcLevels || p.Depth != 1:
		return refused(http.StatusConflict, "invalid-position")
	case h.m.rack[pos] != "":
		return refused(http.StatusConflict, "position-occupied")
	}
	return svcOutcome{status: http.StatusNoContent, apply: func() { h.m.rack[pos] = c }}
}

func (h *svcHarness) predictPlaceOf(id, port, c string) svcOutcome {
	kind, known := svcPorts[port]
	switch {
	case c == "":
		return refused(http.StatusBadRequest, "bad-request")
	case id != "ASRS1":
		return refused(http.StatusNotFound, "asrs-not-found")
	case !known:
		return refused(http.StatusConflict, "unknown-port")
	case kind != asrs.PortInput:
		return refused(http.StatusConflict, "wrong-port-kind")
	case h.m.ports[port] != "":
		return refused(http.StatusConflict, "port-occupied")
	}
	return svcOutcome{status: http.StatusNoContent, apply: func() { h.m.ports[port] = c }}
}

// step advances simulated time: each connected robot publishes as the rule says, then each unit
// reports a change between held and idle.
func (h *svcHarness) step(t *rapid.T) {
	dt := rapid.SampledFrom([]time.Duration{0, time.Second, engine.StateInterval - time.Second, engine.StateInterval, engine.StateInterval + time.Second}).Draw(t, "dt")
	if err := h.e.Step(context.Background(), dt); err != nil {
		t.Fatalf("Step(%v): %v", dt, err)
	}
	h.m.clock += dt
	for _, s := range svcRobots {
		h.publishState(s, false)
	}
	for a := 1; a <= svcAisles; a++ {
		want := asrs.UnitIdle
		if h.m.unitHeld[a] {
			want = asrs.UnitHeld
		}
		if h.m.unitSaid[a] != want {
			h.m.unitSaid[a] = want
			h.m.log = append(h.m.log, fmt.Sprintf("asrs ASRS1 %s A%d %s", asrs.EventUnitState, a, want))
			h.cov.hit("published:unit-" + string(want))
		}
	}
	h.checkLog(t, "step")
}

// instant sends a stateRequest or factsheetRequest instant action (the MQTT path): a disconnected
// robot drops it; else the factsheet (for a factsheetRequest) and the state are published at once.
func (h *svcHarness) instant(t *rapid.T) {
	serial := rapid.SampledFrom(append([]string{"NOPE"}, svcRobots...)).Draw(t, "instantRobot")
	typ := rapid.SampledFrom([]string{"stateRequest", "factsheetRequest"}).Draw(t, "instantType")
	err := h.e.HandleInstantActions(context.Background(), serial, []robot.Action{{ID: h.fresh("i"), Type: typ}})
	r, known := h.m.robots[serial]
	switch {
	case !known:
		if !errors.Is(err, engine.ErrUnknownRobot) {
			t.Fatalf("instant action for %s: %v, want ErrUnknownRobot", serial, err)
		}
		h.cov.hit("refused:instant:unknown")
	case r.disconnected:
		if !errors.Is(err, engine.ErrRobotDisconnected) {
			t.Fatalf("instant action for disconnected %s: %v, want ErrRobotDisconnected", serial, err)
		}
		h.cov.hit("refused:instant:disconnected")
	default:
		if err != nil {
			t.Fatalf("instant action %s for %s: %v", typ, serial, err)
		}
		if typ == "factsheetRequest" {
			h.m.log = append(h.m.log, "factsheet "+serial)
		}
		h.publishState(serial, true)
		h.cov.hit("ok:instant:" + typ)
	}
	h.checkLog(t, "instant")
}

// checkLog: the messages published so far are exactly the ones the model expects.
func (h *svcHarness) checkLog(t *rapid.T, after string) {
	if !slices.Equal(h.rec.log, h.m.log) {
		t.Fatalf("after %s, published:\n got  %q\n want %q", after, h.rec.log, h.m.log)
	}
}

// check: GET /asrs and GET /robots and the active fault list read as the model says.
func (h *svcHarness) check(t *rapid.T) {
	rec := do(h.h, http.MethodGet, "/asrs/ASRS1", "")
	var got asrsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /asrs/ASRS1: %d %s", rec.Code, rec.Body.String())
	}
	want := asrsJSON{ID: "ASRS1", Slots: h.m.rack, Ports: h.m.ports}
	for a := 1; a <= svcAisles; a++ {
		want.Units = append(want.Units, unitJSON{ID: fmt.Sprintf("A%d", a), State: string(h.m.unitSaid[a])})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GET /asrs/ASRS1:\n got  %+v\n want %+v", got, want)
	}
	h.checkRobots(t)
	gotFaults := h.e.ActiveFaults()
	wantFaults := make([]engine.Fault, 0, len(h.m.faults))
	for _, k := range sortedFaultKeys(h.m.faults) {
		wantFaults = append(wantFaults, h.m.faults[k])
	}
	if !reflect.DeepEqual(gotFaults, wantFaults) {
		t.Fatalf("active faults:\n got  %+v\n want %+v", gotFaults, wantFaults)
	}
}

func sortedFaultKeys(m map[string]engine.Fault) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (h *svcHarness) checkRobots(t *rapid.T) {
	rec := do(h.h, http.MethodGet, "/robots", "")
	var page struct {
		Items []robotJSON `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /robots: %d %s", rec.Code, rec.Body.String())
	}
	var want []robotJSON
	for _, s := range svcRobots {
		r := h.m.robots[s]
		want = append(want, robotJSON{SerialNumber: s, StateOfCharge: r.soc, FieldViolation: r.fv, Errors: r.errs()})
	}
	if !reflect.DeepEqual(page.Items, want) {
		t.Fatalf("GET /robots:\n got  %+v\n want %+v", page.Items, want)
	}
	for _, s := range svcRobots {
		if got := h.e.IsDisconnected(s); got != h.m.robots[s].disconnected {
			t.Fatalf("IsDisconnected(%s) = %v, the model says %v", s, got, !got)
		}
	}
}

// svcCoverage is the modelCoverage of this package (outcome labels; nil counts nothing).
type svcCoverage struct{ hits map[string]int }

func (c *svcCoverage) hit(label string) {
	if c != nil {
		c.hits[label]++
	}
}

func runAdminServiceModel(t *testing.T, cov *svcCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newSvcHarness(t, cov)
		actions := map[string]func(*rapid.T){
			"seed": h.seed, "place": h.place, "fault": h.fault, "fault2": h.fault, "retry": h.retry, "reuse": h.reuse,
			"step": h.step, "step2": h.step, "instant": h.instant, "": h.check,
		}
		if cov != nil {
			for name, act := range actions {
				if name != "" {
					actions[name] = func(t *rapid.T) { act(t); cov.hit("action:" + name) }
				}
			}
		}
		t.Repeat(actions)
	})
}

// TestAdminServiceModelProp: the admin API over the real engine answers every command (seed,
// port placement, each fault kind, instant actions, time steps) with the status and problem code
// the model predicts; a kept Idempotency-Key answer (a 204 or a FINAL refusal) is replayed byte
// for byte with Idempotency-Replayed: true and runs nothing (no second message is published), a
// RETRYABLE refusal releases its key so a retry runs again, and another request under a kept key
// is idempotency-key-reused. After every step the published messages (connection, factsheet and
// state of each robot, unit states of the AS/RS: type, subject and count) and the views of
// GET /asrs, GET /robots and the active fault list are exactly the model's.
func TestAdminServiceModelProp(t *testing.T) { runAdminServiceModel(t, nil) }

// TestAdminServiceModelPropCoverage: across three pooled runs every command, every refusal, every
// replay path and every publishing rule is reached.
func TestAdminServiceModelPropCoverage(t *testing.T) {
	cov := &svcCoverage{hits: map[string]int{}}
	for range 3 {
		runAdminServiceModel(t, cov)
	}
	t.Logf("hits %v", cov.hits)
	var missing []string
	for _, l := range []string{"action:seed", "action:place", "action:fault", "action:retry", "action:reuse", "action:step", "action:instant",
		"ok:seed", "ok:place", "ok:fault", "refused:seed:bad-request", "refused:seed:asrs-not-found", "refused:seed:invalid-position",
		"refused:seed:position-occupied", "refused:place:unknown-port", "refused:place:wrong-port-kind", "refused:place:port-occupied",
		"refused:fault:robot-not-found", "refused:fault:asrs-not-found", "refused:fault:invalid-position", "refused:fault:unknown-port",
		"refused:fault:wrong-port-kind", "refused:fault:unknown-fault-kind", "replayed:204", "replayed:404", "replayed:409", "key-reused",
		"retry:released-key-runs-again", "key-released:port-occupied", "key-released:position-occupied",
		"published:broken", "published:online", "published:unit-HELD", "published:unit-IDLE", "state:unchanged-kept",
		"ok:instant:stateRequest", "ok:instant:factsheetRequest", "refused:instant:unknown", "refused:instant:disconnected"} {
		if cov.hits[l] == 0 {
			missing = append(missing, l)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("the generator never reached %v", missing)
	}
}
