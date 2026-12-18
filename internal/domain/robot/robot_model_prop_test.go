package robot

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// modelPeripherals is the world around the model robot: a ledger of what it picked and dropped.
type modelPeripherals struct {
	fail    bool
	carried string
	picks   int
	drops   int
}

func (p *modelPeripherals) Pick(_, loadID string) error {
	if p.fail {
		return errors.New("peripheral refused")
	}
	p.carried = loadID
	p.picks++
	return nil
}

func (p *modelPeripherals) Drop(_, loadID string) error {
	if p.fail {
		return errors.New("peripheral refused")
	}
	if loadID != p.carried {
		return fmt.Errorf("dropping %q but %q was picked", loadID, p.carried)
	}
	p.carried = ""
	p.drops++
	return nil
}

// robotModel drives one Robot against a reference model of the accepted order (cur) and a
// ledger of its peripheral calls, and checks the invariants of the VDA 5050 state after
// every action.
type robotModel struct {
	r   *Robot
	cfg Config
	per *modelPeripherals
	cur *Order // the order the robot executes, as the VDA 5050 acceptance rules merge it; nil: none

	ids     int
	blocked bool
	fv      bool
	status  map[string]ActionStatus // last seen status of each action of the current order
	orderN  int
}

func newRobotModel(t *rapid.T) *robotModel {
	cfg := Config{
		Manufacturer: "EMU", SerialNumber: "R1", Start: Position{MapID: "M"},
		Speed:             rapid.Float64Range(0.5, 3).Draw(t, "speed"),
		DrainPerMeter:     rapid.SampledFrom([]float64{0, 0.5, 2, 10}).Draw(t, "drain"),
		ChargePerSecond:   rapid.Float64Range(0, 5).Draw(t, "charge"),
		ActionDuration:    time.Duration(rapid.IntRange(0, 3000).Draw(t, "actionMs")) * time.Millisecond,
		PositionTolerance: 0.5,
	}
	return &robotModel{r: New(cfg), cfg: cfg, per: &modelPeripherals{}, status: map[string]ActionStatus{}}
}

func (h *robotModel) next(prefix string) string {
	h.ids++
	return fmt.Sprintf("%s%d", prefix, h.ids)
}

// drawNodes draws n nodes starting at first; the first k are released, the rest are the horizon.
func (h *robotModel) drawNodes(t *rapid.T, first Node, n, k int) []Node {
	nodes := []Node{first}
	for i := 1; i < n; i++ {
		nodes = append(nodes, Node{
			ID: h.next("n"), Seq: first.Seq + uint32(i), Released: i < k,
			Pos:     Position{X: float64(rapid.IntRange(0, 6).Draw(t, "x")), Y: float64(rapid.IntRange(0, 6).Draw(t, "y")), MapID: "M"},
			Actions: h.drawActions(t),
		})
	}
	return nodes
}

func (h *robotModel) drawActions(t *rapid.T) []Action {
	n := rapid.IntRange(0, 2).Draw(t, "nActions")
	out := make([]Action, 0, n)
	for i := 0; i < n; i++ {
		typ := rapid.SampledFrom([]string{"pick", "drop", "startCharging", "stopCharging"}).Draw(t, "actionType")
		out = append(out, Action{ID: h.next("a"), Type: typ, Params: map[string]string{"loadId": rapid.SampledFrom([]string{"L1", "L2"}).Draw(t, "load")}})
	}
	return out
}

func (h *robotModel) drawEdges(t *rapid.T, nodes []Node) []Edge {
	edges := make([]Edge, 0, len(nodes))
	for i := 1; i < len(nodes); i++ {
		edges = append(edges, Edge{
			ID: h.next("e"), Seq: nodes[i-1].Seq + 1, Released: nodes[i].Released,
			StartNodeID: nodes[i-1].ID, EndNodeID: nodes[i].ID,
			MaxSpeed: rapid.SampledFrom([]float64{0, 0.5, 2}).Draw(t, "maxSpeed"),
		})
	}
	return edges
}

func (h *robotModel) drawOrder(t *rapid.T, id string, updateID uint32, first Node) Order {
	n := rapid.IntRange(1, 5).Draw(t, "nNodes")
	k := rapid.IntRange(1, n).Draw(t, "nReleased")
	nodes := h.drawNodes(t, first, n, k)
	return Order{ID: id, UpdateID: updateID, Nodes: nodes, Edges: h.drawEdges(t, nodes)}
}

// stripped is a Snapshot without the (bounded, rejection-fed) error list.
func stripped(s State) State {
	s.Errors = nil
	return s
}

// notFinished reports, from the outside, whether the current order still has work to do.
func (h *robotModel) notFinished(s State) bool {
	if h.cur == nil {
		return false
	}
	if len(s.NodeStates) > 0 {
		return true
	}
	for _, a := range s.ActionStates {
		if a.Status != ActionFinished {
			return true
		}
	}
	return false
}

func (h *robotModel) accepted(o Order) {
	cp := cloneOrder(o)
	h.cur = &cp
	clear(h.status)
}

// newOrder offers a fresh order whose first node is at the robot, is the last node id but
// elsewhere, or is far away.
func (h *robotModel) newOrder(t *rapid.T) {
	before := h.r.Snapshot()
	where := rapid.IntRange(0, 2).Draw(t, "where")
	if where == 1 && before.LastNodeID == "" {
		where = 0 // no node to claim yet
	}
	first := Node{ID: h.next("n"), Seq: 0, Released: true, Pos: before.Position, Actions: h.drawActions(t)}
	switch where {
	case 1:
		first.ID = before.LastNodeID
		first.Pos = Position{X: 5, Y: 5, MapID: "M"}
	case 2:
		first.Pos = Position{X: before.Position.X + 3, Y: before.Position.Y + 3, MapID: "M"}
	}
	h.orderN++
	o := h.drawOrder(t, fmt.Sprintf("order-%d", h.orderN), uint32(rapid.IntRange(0, 3).Draw(t, "updateId")), first)
	err := h.r.AcceptOrder(o)
	after := h.r.Snapshot()
	if err != nil {
		h.checkRejected(t, before, after, err)
		requireReject(t, err, ErrInvalidOrder)
		if where != 2 && !h.notFinished(before) {
			t.Fatalf("a new order was refused (%v) although the robot has no unfinished order (%+v)", err, before)
		}
		return
	}
	if where == 2 {
		t.Fatalf("an order starting %v away from the robot was accepted", dist(before.Position, first.Pos))
	}
	if h.notFinished(before) {
		t.Fatalf("a new order was accepted while the previous one is unfinished: %+v", before)
	}
	if after.OrderID != o.ID || after.OrderUpdateID != o.UpdateID || after.LastNodeID != first.ID || after.Position != first.Pos {
		t.Fatalf("accepting a new order left %+v, order %+v", after, o)
	}
	h.accepted(o)
}

// update offers an update of the current order: built to be valid, so it must be accepted
// exactly when its updateId is newer; the merged order is the reference model.
func (h *robotModel) update(t *rapid.T) {
	if h.cur == nil {
		t.Skip("no order to update")
	}
	end := 0
	for i, n := range h.cur.Nodes {
		if n.Released {
			end = i
		}
	}
	base := h.cur.Nodes[end]
	delta := rapid.IntRange(-1, 2).Draw(t, "updateDelta")
	uid := int64(h.cur.UpdateID) + int64(delta)
	if uid < 0 {
		uid = 0
	}
	m := rapid.IntRange(1, 3).Draw(t, "nNew")
	nodes := h.drawNodes(t, Node{ID: base.ID, Seq: base.Seq, Released: true}, m+1, rapid.IntRange(1, m+1).Draw(t, "nNewReleased"))
	upd := Order{ID: h.cur.ID, UpdateID: uint32(uid), Nodes: nodes, Edges: h.drawEdges(t, nodes)}
	before := h.r.Snapshot()
	err := h.r.AcceptOrder(upd)
	after := h.r.Snapshot()
	switch {
	case uid < int64(h.cur.UpdateID):
		requireReject(t, err, ErrOutdatedUpdate)
		h.checkRejected(t, before, after, err)
	case uid == int64(h.cur.UpdateID):
		requireReject(t, err, ErrSameUpdateID)
		h.checkRejected(t, before, after, err)
	default:
		if err != nil {
			t.Fatalf("a valid newer update (%d > %d) was refused: %v", uid, h.cur.UpdateID, err)
		}
		merged := Order{ID: h.cur.ID, UpdateID: upd.UpdateID,
			Nodes: append(append([]Node{}, h.cur.Nodes[:end+1]...), cloneOrder(upd).Nodes[1:]...),
			Edges: append(append([]Edge{}, h.cur.Edges[:end]...), upd.Edges...)}
		h.cur = &merged
		if after.OrderUpdateID != upd.UpdateID || after.OrderID != upd.ID {
			t.Fatalf("update not reflected: %+v", after)
		}
	}
}

func requireReject(t *rapid.T, err error, want string) {
	t.Helper()
	var re *RejectError
	if !errors.As(err, &re) || re.Type != want {
		t.Fatalf("got error %v, want a reject of type %s", err, want)
	}
}

// checkRejected: a rejection changes nothing but the error list, which gains the rejection.
func (h *robotModel) checkRejected(t *rapid.T, before, after State, err error) {
	t.Helper()
	if !reflect.DeepEqual(stripped(before), stripped(after)) {
		t.Fatalf("a rejected order (%v) changed the state:\nbefore %+v\nafter  %+v", err, before, after)
	}
}

// badOrder offers a structurally invalid order: it must be refused as VALIDATION_FAILURE and change nothing.
func (h *robotModel) badOrder(t *rapid.T) {
	before := h.r.Snapshot()
	o := h.drawOrder(t, h.next("bad"), 0, Node{ID: h.next("n"), Released: true, Pos: before.Position})
	switch rapid.IntRange(0, 5).Draw(t, "defect") {
	case 0:
		o.Edges = append(o.Edges, Edge{ID: "extra"})
	case 1:
		o.Nodes[0].Released = false
	case 2:
		o.Nodes = append(o.Nodes, Node{ID: "late", Released: false}, Node{ID: "later", Released: true})
		o.Edges = h.drawEdges(t, o.Nodes)
	case 3:
		o.Nodes[0].Actions = []Action{{ID: "x", Type: "teleport"}}
	case 4:
		o.ID = ""
	default:
		if len(o.Edges) == 0 {
			o.Nodes = append(o.Nodes, Node{ID: "tail", Released: true})
			o.Edges = []Edge{{ID: "e", StartNodeID: "wrong", EndNodeID: "tail"}}
		} else {
			o.Edges[0].StartNodeID = "wrong"
		}
	}
	err := h.r.AcceptOrder(o)
	requireReject(t, err, ErrValidation)
	h.checkRejected(t, before, h.r.Snapshot(), err)
}

// flood sends more instant actions and bad orders than the report keeps: the report stays bounded and
// holds the newest entries.
func (h *robotModel) flood(t *rapid.T) {
	last := ""
	for i := 0; i < MaxReported+rapid.IntRange(1, 20).Draw(t, "extra"); i++ {
		last = h.next("i")
		if err := h.r.InstantAction(Action{ID: last, Type: "stateRequest"}); err != nil {
			t.Fatalf("stateRequest refused: %v", err)
		}
		_ = h.r.AcceptOrder(Order{ID: ""}) // each refusal adds an error
	}
	s := h.r.Snapshot()
	if len(s.InstantActionStates) != MaxReported || !slices.ContainsFunc(s.InstantActionStates, func(a ActionState) bool { return a.ID == last }) {
		t.Fatalf("%d instant action states after a flood, newest %s present: %v", len(s.InstantActionStates), last, s.InstantActionStates)
	}
	if n := len(s.Errors); n < MaxReported || n > MaxReported+2 {
		t.Fatalf("%d errors after a flood of refusals, want %d (plus the injected faults)", n, MaxReported)
	}
}

func (h *robotModel) tick(t *rapid.T) {
	before := h.r.Snapshot()
	dt := time.Duration(rapid.IntRange(0, 4000).Draw(t, "dtMs")) * time.Millisecond
	h.r.Tick(dt, h.per)
	after := h.r.Snapshot()
	h.checkMovement(t, before, after, dt)
	h.checkBattery(t, before, after)
}

func (h *robotModel) checkMovement(t *rapid.T, before, after State, dt time.Duration) {
	moved := dist(before.Position, after.Position)
	if limit := h.cfg.Speed*dt.Seconds() + 1e-6; moved > limit {
		t.Fatalf("moved %.6f m in %v at %.3f m/s (limit %.6f)", moved, dt, h.cfg.Speed, limit)
	}
	idle := h.cur == nil || h.blocked || h.fv || before.Charging || before.StateOfCharge <= 0
	if idle && (after.Position != before.Position || after.Driving) {
		t.Fatalf("a held robot moved or reported driving: blocked=%v fv=%v charging=%v soc=%v order=%v\nbefore %+v\nafter  %+v",
			h.blocked, h.fv, before.Charging, before.StateOfCharge, h.cur != nil, before, after)
	}
	if after.Driving && (h.cur == nil || len(after.NodeStates) == 0 || h.blocked || h.fv || after.StateOfCharge < 0) {
		t.Fatalf("driving without an edge ahead or while held: %+v", after)
	}
}

func (h *robotModel) checkBattery(t *rapid.T, before, after State) {
	if before.Charging && after.StateOfCharge < before.StateOfCharge {
		t.Fatalf("charging lowered the battery: %v -> %v", before.StateOfCharge, after.StateOfCharge)
	}
	if !before.Charging && after.StateOfCharge > before.StateOfCharge {
		t.Fatalf("the battery rose without charging: %v -> %v", before.StateOfCharge, after.StateOfCharge)
	}
	if h.cfg.DrainPerMeter > 0 && !before.Charging && !after.Charging {
		moved := dist(before.Position, after.Position)
		if drop, need := before.StateOfCharge-after.StateOfCharge, h.cfg.DrainPerMeter*moved; drop+1e-6 < need {
			t.Fatalf("drove %.4f m but the battery fell only %.4f (need >= %.4f)", moved, drop, need)
		}
	}
}

func (h *robotModel) setBlocked(t *rapid.T) {
	h.blocked = rapid.Bool().Draw(t, "blocked")
	h.r.SetBlocked(h.blocked)
}

func (h *robotModel) setFieldViolation(t *rapid.T) {
	h.fv = rapid.Bool().Draw(t, "fieldViolation")
	h.r.SetFieldViolation(h.fv)
}

func (h *robotModel) setSoC(t *rapid.T) {
	v := rapid.Float64Range(-50, 150).Draw(t, "soc")
	h.r.SetStateOfCharge(v)
	if got, want := h.r.Snapshot().StateOfCharge, math.Max(0, math.Min(100, v)); got != want {
		t.Fatalf("SetStateOfCharge(%v) = %v, want %v", v, got, want)
	}
}

func (h *robotModel) setPeripheralFailure(t *rapid.T) { h.per.fail = rapid.Bool().Draw(t, "fail") }

// instant offers an instant action of any type, including unsupported ones.
func (h *robotModel) instant(t *rapid.T) {
	typ := rapid.SampledFrom([]string{"cancelOrder", "startCharging", "stopCharging", "stateRequest", "factsheetRequest", "reboot"}).Draw(t, "instantType")
	id := h.next("i")
	if rapid.Bool().Draw(t, "reuseId") && h.ids > 3 {
		id = fmt.Sprintf("i%d", h.ids-3) // an id seen before is updated in place
	}
	hadOrder := h.cur != nil
	err := h.r.InstantAction(Action{ID: id, Type: typ})
	s := h.r.Snapshot()
	found := false
	for _, st := range s.InstantActionStates {
		if st.ID == id {
			found = true
			wantStatus := ActionFinished
			if err != nil {
				wantStatus = ActionFailed
			}
			if st.Status != wantStatus {
				t.Fatalf("instant action %s %s: status %s with err=%v", typ, id, st.Status, err)
			}
		}
	}
	if !found {
		t.Fatalf("instant action %s (%s) is not reported in %+v", id, typ, s.InstantActionStates)
	}
	switch typ {
	case "reboot":
		requireReject(t, err, ErrInvalidInstantAction)
	case "cancelOrder":
		h.checkCancel(t, err, hadOrder, s)
	default:
		if err != nil {
			t.Fatalf("%s refused: %v", typ, err)
		}
	}
}

func (h *robotModel) checkCancel(t *rapid.T, err error, hadOrder bool, s State) {
	if !hadOrder {
		requireReject(t, err, ErrNoOrderToCancel)
		return
	}
	if err != nil {
		t.Fatalf("cancelOrder of an active order refused: %v", err)
	}
	if len(s.NodeStates) != 0 || len(s.EdgeStates) != 0 || s.Driving {
		t.Fatalf("a cancelled robot still has work or drives: %+v", s)
	}
	if h.cur != nil && s.OrderID != h.cur.ID {
		t.Fatalf("cancel dropped the order id %q (now %q): VDA 5050 keeps it", h.cur.ID, s.OrderID)
	}
	h.cur = nil
}

// check holds after every action.
func (h *robotModel) check(t *rapid.T) {
	s := h.r.Snapshot()
	h.checkBounds(t, s)
	h.checkFaultReporting(t, s)
	h.checkLoad(t, s)
	h.checkActionStates(t, s)
	h.checkOrderProgress(t, s)
}

func (h *robotModel) checkBounds(t *rapid.T, s State) {
	if s.StateOfCharge < 0 || s.StateOfCharge > 100 || math.IsNaN(s.StateOfCharge) {
		t.Fatalf("state of charge %v out of 0..100", s.StateOfCharge)
	}
	for _, v := range []float64{s.Position.X, s.Position.Y, s.Position.Theta} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			t.Fatalf("non-finite position %+v", s.Position)
		}
	}
	if len(s.Errors) > MaxReported+2 || len(s.InstantActionStates) > MaxReported {
		t.Fatalf("unbounded report: %d errors, %d instant action states", len(s.Errors), len(s.InstantActionStates))
	}
}

func (h *robotModel) checkFaultReporting(t *rapid.T, s State) {
	has := func(typ string) bool {
		for _, e := range s.Errors {
			if e.Type == typ {
				return true
			}
		}
		return false
	}
	if h.blocked != has(ErrRobotBlocked) {
		t.Fatalf("blocked=%v but errors %+v", h.blocked, s.Errors)
	}
	if (s.StateOfCharge <= 0) != has(ErrBatteryEmpty) {
		t.Fatalf("soc=%v but errors %+v", s.StateOfCharge, s.Errors)
	}
	if s.FieldViolation != h.fv || has("FIELD_VIOLATION") {
		t.Fatalf("field violation reported as %v, injected %v (it is never an error): %+v", s.FieldViolation, h.fv, s.Errors)
	}
}

func (h *robotModel) checkLoad(t *rapid.T, s State) {
	if s.LoadID != h.per.carried {
		t.Fatalf("robot load %q, peripherals say %q", s.LoadID, h.per.carried)
	}
	if want := h.per.picks - h.per.drops; (s.LoadID != "") != (want == 1) || want < 0 || want > 1 {
		t.Fatalf("picks=%d drops=%d but load %q", h.per.picks, h.per.drops, s.LoadID)
	}
}

// checkActionStates: FINISHED and FAILED are final for the life of an order.
func (h *robotModel) checkActionStates(t *rapid.T, s State) {
	for _, a := range s.ActionStates {
		if prev, ok := h.status[a.ID]; ok && (prev == ActionFinished || prev == ActionFailed) && a.Status != prev {
			t.Fatalf("action %s went from %s to %s", a.ID, prev, a.Status)
		}
		h.status[a.ID] = a.Status
	}
}

// checkOrderProgress compares the nodes still ahead with the reference order.
func (h *robotModel) checkOrderProgress(t *rapid.T, s State) {
	if len(s.NodeStates) != len(s.EdgeStates) {
		t.Fatalf("%d node states but %d edge states", len(s.NodeStates), len(s.EdgeStates))
	}
	horizon := false
	for _, n := range s.NodeStates {
		if horizon && n.Released {
			t.Fatalf("a released node follows the horizon: %+v", s.NodeStates)
		}
		horizon = horizon || !n.Released
	}
	if h.cur == nil {
		if len(s.NodeStates) != 0 {
			t.Fatalf("no order, but node states %+v", s.NodeStates)
		}
		return
	}
	at := -1
	for i, n := range h.cur.Nodes {
		if n.ID == s.LastNodeID {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("last node %q is not in the order %+v", s.LastNodeID, h.cur.Nodes)
	}
	var want []NodeState
	for _, n := range h.cur.Nodes[at+1:] {
		want = append(want, NodeState{ID: n.ID, Seq: n.Seq, Released: n.Released})
	}
	if !reflect.DeepEqual(want, s.NodeStates) {
		t.Fatalf("node states %+v, the model expects %+v", s.NodeStates, want)
	}
}

// TestRobotModelProp: a state-machine test of Robot against a reference model of VDA 5050 order
// acceptance (new order, update, outdated/same update, rejection leaves the state alone,
// cancel), movement (never faster than the speed, held by faults, battery bounds and drain),
// peripherals (the load follows the ledger of picks and drops) and error reporting.
func TestRobotModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := newRobotModel(t)
		t.Repeat(map[string]func(*rapid.T){
			"newOrder":   h.newOrder,
			"update":     h.update,
			"badOrder":   h.badOrder,
			"tick":       h.tick,
			"block":      h.setBlocked,
			"field":      h.setFieldViolation,
			"soc":        h.setSoC,
			"peripheral": h.setPeripheralFailure,
			"instant":    h.instant,
			"flood":      h.flood,
			"":           h.check,
		})
	})
}
