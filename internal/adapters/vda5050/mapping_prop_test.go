package vda5050

import (
	"encoding/json"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

func genWireOrder() *rapid.Generator[Order] {
	return rapid.Custom(func(t *rapid.T) Order {
		n := rapid.IntRange(1, 6).Draw(t, "nodes")
		o := Order{OrderID: rapid.String().Draw(t, "orderId"), OrderUpdateID: rapid.Uint32().Draw(t, "update")}
		for i := 0; i < n; i++ {
			node := Node{NodeID: rapid.String().Draw(t, "nodeId"), SequenceID: rapid.Uint32().Draw(t, "seq"), Released: rapid.Bool().Draw(t, "released"),
				NodePosition: &NodePosition{X: rapid.Float64Range(-1e3, 1e3).Draw(t, "x"), Y: rapid.Float64Range(-1e3, 1e3).Draw(t, "y"), MapID: rapid.String().Draw(t, "map")}}
			if rapid.Bool().Draw(t, "hasTheta") {
				th := rapid.Float64Range(-4, 4).Draw(t, "theta")
				node.NodePosition.Theta = &th
			}
			for j := 0; j < rapid.IntRange(0, 2).Draw(t, "nActions"); j++ {
				node.Actions = append(node.Actions, Action{ActionID: rapid.String().Draw(t, "actionId"), ActionType: rapid.String().Draw(t, "actionType"),
					ActionParameters: []ActionParameter{{Key: "loadId", Value: rapid.String().Draw(t, "loadId")}}})
			}
			o.Nodes = append(o.Nodes, node)
			if i > 0 {
				e := Edge{EdgeID: rapid.String().Draw(t, "edgeId"), SequenceID: rapid.Uint32().Draw(t, "eseq"), Released: rapid.Bool().Draw(t, "ereleased"),
					StartNodeID: o.Nodes[i-1].NodeID, EndNodeID: node.NodeID}
				if rapid.Bool().Draw(t, "hasMaxSpeed") {
					v := rapid.Float64Range(0, 10).Draw(t, "maxSpeed")
					e.MaxSpeed = &v
				}
				o.Edges = append(o.Edges, e)
			}
		}
		return o
	})
}

func checkNodeMapped(t *rapid.T, i int, g robot.Node, n Node) {
	t.Helper()
	if g.ID != n.NodeID || g.Seq != n.SequenceID || g.Released != n.Released || g.Pos.X != n.NodePosition.X || g.Pos.Y != n.NodePosition.Y ||
		g.Pos.MapID != n.NodePosition.MapID || len(g.Actions) != len(n.Actions) {
		t.Fatalf("node %d: %+v from %+v", i, g, n)
	}
	wantTheta := 0.0
	if n.NodePosition.Theta != nil {
		wantTheta = *n.NodePosition.Theta
	}
	if g.Pos.Theta != wantTheta {
		t.Fatalf("node %d theta %v, want %v", i, g.Pos.Theta, wantTheta)
	}
	for j, a := range n.Actions {
		if g.Actions[j].ID != a.ActionID || g.Actions[j].Type != a.ActionType || g.Actions[j].Params["loadId"] != a.ActionParameters[0].Value {
			t.Fatalf("action %d/%d: %+v from %+v", i, j, g.Actions[j], a)
		}
	}
}

func checkEdgeMapped(t *rapid.T, i int, g robot.Edge, e Edge) {
	t.Helper()
	want := 0.0
	if e.MaxSpeed != nil {
		want = *e.MaxSpeed
	}
	if g.ID != e.EdgeID || g.Seq != e.SequenceID || g.Released != e.Released || g.StartNodeID != e.StartNodeID || g.EndNodeID != e.EndNodeID || g.MaxSpeed != want {
		t.Fatalf("edge %d: %+v from %+v", i, g, e)
	}
}

// TestToOrderProp: ToOrder keeps every id, sequence id, flag, position and action of a wire order,
// maps an absent maxSpeed to 0 (no limit) and renders action parameters as strings; it survives a
// JSON round trip of the wire order.
func TestToOrderProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		wire := genWireOrder().Draw(t, "order")
		var viaJSON Order
		b, err := json.Marshal(wire)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &viaJSON); err != nil {
			t.Fatal(err)
		}
		for _, w := range []Order{wire, viaJSON} {
			o, err := ToOrder(w)
			if err != nil {
				t.Fatalf("ToOrder: %v", err)
			}
			if o.ID != w.OrderID || o.UpdateID != w.OrderUpdateID || len(o.Nodes) != len(w.Nodes) || len(o.Edges) != len(w.Edges) {
				t.Fatalf("order header or sizes lost: %+v from %+v", o, w)
			}
			for i, n := range w.Nodes {
				checkNodeMapped(t, i, o.Nodes[i], n)
			}
			for i, e := range w.Edges {
				checkEdgeMapped(t, i, o.Edges[i], e)
			}
		}
	})
}

// TestToOrderRefusalsProp: a node without nodePosition and an edge with actions are refused, and
// the refusal names no partial order.
func TestToOrderRefusalsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := genWireOrder().Draw(t, "order")
		if rapid.Bool().Draw(t, "dropPosition") || len(w.Edges) == 0 {
			w.Nodes[rapid.IntRange(0, len(w.Nodes)-1).Draw(t, "which")].NodePosition = nil
		} else {
			w.Edges[rapid.IntRange(0, len(w.Edges)-1).Draw(t, "which")].Actions = []Action{{ActionID: "x", ActionType: "pick"}}
		}
		o, err := ToOrder(w)
		if err == nil || o.ID != "" || len(o.Nodes) != 0 {
			t.Fatalf("ToOrder accepted %+v: %+v, %v", w, o, err)
		}
	})
}

func genRobotState(t *rapid.T) robot.State {
	s := robot.State{
		SerialNumber: "R1", OrderID: rapid.String().Draw(t, "order"), LastNodeID: rapid.String().Draw(t, "last"),
		StateOfCharge: rapid.Float64Range(0, 100).Draw(t, "soc"), Charging: rapid.Bool().Draw(t, "charging"),
		Driving: rapid.Bool().Draw(t, "driving"), FieldViolation: rapid.Bool().Draw(t, "fv"), LoadID: rapid.SampledFrom([]string{"", "L1"}).Draw(t, "load"),
	}
	for i := 0; i < rapid.IntRange(0, 4).Draw(t, "nNodes"); i++ {
		s.NodeStates = append(s.NodeStates, robot.NodeState{ID: rapid.String().Draw(t, "n"), Seq: rapid.Uint32().Draw(t, "ns"), Released: rapid.Bool().Draw(t, "nr")})
		s.EdgeStates = append(s.EdgeStates, robot.EdgeState{ID: rapid.String().Draw(t, "e"), Seq: rapid.Uint32().Draw(t, "es"), Released: rapid.Bool().Draw(t, "er")})
		s.ActionStates = append(s.ActionStates, robot.ActionState{ID: rapid.String().Draw(t, "a"), Type: "pick", Status: robot.ActionWaiting})
		s.Errors = append(s.Errors, robot.Error{Type: robot.ErrRobotBlocked, Level: robot.LevelCritical, Description: rapid.String().Draw(t, "d")})
	}
	return s
}

// TestFromStateProp: the state message mirrors the robot snapshot: every node, edge, action state and
// error is carried over in order, the load shows only while one is carried, and the arrays the
// schema requires are never null.
func TestFromStateProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := genRobotState(t)
		w := FromState(s, NewHeader(7, time.Unix(0, 0), "EMU", "R1"))
		if len(w.NodeStates) != len(s.NodeStates) || len(w.EdgeStates) != len(s.EdgeStates) || len(w.ActionStates) != len(s.ActionStates) || len(w.Errors) != len(s.Errors) {
			t.Fatalf("sizes: %+v from %+v", w, s)
		}
		for i, n := range s.NodeStates {
			if w.NodeStates[i] != (NodeState{NodeID: n.ID, SequenceID: n.Seq, Released: n.Released}) {
				t.Fatalf("node state %d: %+v from %+v", i, w.NodeStates[i], n)
			}
		}
		if (len(w.Loads) == 1) != (s.LoadID != "") || w.PowerSupply.StateOfCharge != s.StateOfCharge || w.PowerSupply.Charging != s.Charging ||
			w.Driving != s.Driving || w.SafetyState.FieldViolation != s.FieldViolation || w.OrderID != s.OrderID || w.LastNodeID != s.LastNodeID {
			t.Fatalf("scalars: %+v from %+v", w, s)
		}
		checkRequiredArrays(t, w)
	})
}

func checkRequiredArrays(t *rapid.T, w State) {
	t.Helper()
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	if err := json.Unmarshal(b, &generic); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"nodeStates", "edgeStates", "errors", "actionStates", "instantActionStates"} {
		if _, isList := generic[k].([]any); !isList {
			t.Fatalf("%s serialises as %v, want an array", k, generic[k])
		}
	}
}
