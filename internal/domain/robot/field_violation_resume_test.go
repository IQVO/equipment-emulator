package robot

// The ROBOT_FIELD_VIOLATION fault kind in the domain (ADR 0009): the resume
// exactness on a route longer than one edge, and a violation on a node.

import (
	"math"
	"testing"
	"time"
)

// assertSamePlace fails unless got, a resumed robot, and want, a robot that
// was never violated, are at the same position on the same order.
func assertSamePlace(t *testing.T, got, want State) {
	t.Helper()
	if got.LastNodeID != want.LastNodeID || !got.Driving || got.OrderID != want.OrderID ||
		math.Abs(got.Position.X-want.Position.X) > 1e-9 || math.Abs(got.Position.Y-want.Position.Y) > 1e-9 ||
		len(got.NodeStates) != len(want.NodeStates) || len(got.EdgeStates) != len(want.EdgeStates) {
		t.Fatalf("the resumed robot = %+v\nwant the never-violated robot's state %+v", got, want)
	}
}

// assertHeldWhileViolated ticks nothing: it fails unless s is a robot held at
// x 24 on its order with the violation reported and no error.
func assertHeldWhileViolated(t *testing.T, s State) {
	t.Helper()
	if s.Position.X != 24 || s.Driving || !s.FieldViolation || len(s.Errors) != 0 || s.OrderID != "o1" {
		t.Fatalf("while violated: %+v", s)
	}
}

// A robot violated mid-edge, held for several ticks, then
// cleared continues the SAME order from the SAME position: with the same total
// driving time it ends exactly where a never-violated robot ends. The order has
// three edges and the violation hits on the SECOND edge, so a clear that reset
// the position (back to the departed node) or the route index (next = 0) shows.
func TestAFieldViolationKeepsThePositionAndTheRouteIndex(t *testing.T) {
	p := &fakePeripherals{}
	plain := New(cfg())
	_ = plain.AcceptOrder(longRoute())
	plain.Tick(25*time.Second, p) // 25 s of driving: past n2 and n3, 5 m along e3
	want := plain.Snapshot()
	if want.Position.X != 25 || want.LastNodeID != "n3" || !want.Driving {
		t.Fatalf("setup: the never-violated robot = %+v", want)
	}

	v := New(cfg())
	_ = v.AcceptOrder(longRoute())
	v.Tick(24*time.Second, p) // 4 m past n3, mid-edge e3 (route index 2)
	v.SetFieldViolation(true)
	for range 7 { // seven ticks held: no movement at all
		v.Tick(2*time.Second, p)
		assertHeldWhileViolated(t, v.Snapshot())
	}
	v.SetFieldViolation(false)
	v.Tick(1*time.Second, p) // 24 s + 1 s = the same 25 s of driving
	got := v.Snapshot()
	assertSamePlace(t, got, want)
	if got.FieldViolation || len(got.Errors) != 0 {
		t.Fatalf("after the clear: %+v", got)
	}
}

// longRoute is n1(0) -> n2(10) -> n3(20) -> n4(30) at 1 m/s.
func longRoute() Order {
	return Order{ID: "o1", Nodes: []Node{node("n1", 0, 0, true), node("n2", 2, 10, true), node("n3", 4, 20, true), node("n4", 6, 30, true)},
		Edges: []Edge{edge("e1", 1, "n1", "n2", true), edge("e2", 3, "n2", "n3", true), edge("e3", 5, "n3", "n4", true)}}
}

// A violation injected while the robot stands on a node (not driving) holds it
// there: it does not start the next edge, and runs no action.
func TestAFieldViolationOnANodeDoesNotStartTheNextEdge(t *testing.T) {
	p := &fakePeripherals{}
	r := New(cfg())
	_ = r.AcceptOrder(straight())
	r.Tick(10*time.Second, p) // exactly on n2
	if s := r.Snapshot(); s.LastNodeID != "n2" || s.Driving {
		t.Fatalf("setup: %+v", s)
	}
	r.SetFieldViolation(true)
	r.Tick(5*time.Second, p)
	if s := r.Snapshot(); s.Position.X != 10 || s.Driving || !s.FieldViolation || len(s.Errors) != 0 {
		t.Fatalf("violated on a node: %+v", s)
	}
	r.SetFieldViolation(false)
	r.Tick(5*time.Second, p)
	s := r.Snapshot()
	if s.Position.X != 10 || s.FieldViolation || len(s.Errors) != 0 || s.LastNodeID != "n2" {
		t.Fatalf("cleared on a node: %+v", s)
	}
}
