package asrs

import (
	"errors"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func requireReason(t *rapid.T, err error, want string) {
	t.Helper()
	var re *RejectError
	if !errors.As(err, &re) || re.Reason != want {
		t.Fatalf("got error %v, want reason %s", err, want)
	}
}

// TestJobDurationProp: a lone job takes exactly Base + PerLevel*level + PerSlot*slot of the
// deeper position (the source of a retrieve, or of a move that goes down): not done a moment
// before, done at that time.
func TestJobDurationProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tm := Timing{
			Base:     time.Duration(rapid.IntRange(0, 5000).Draw(t, "base")) * time.Millisecond,
			PerLevel: time.Duration(rapid.IntRange(0, 900).Draw(t, "perLevel")) * time.Millisecond,
			PerSlot:  time.Duration(rapid.IntRange(0, 900).Draw(t, "perSlot")) * time.Millisecond,
		}
		l := Layout{Aisles: 1, Levels: 4, Slots: 6, Ports: []Port{{ID: "I", Aisle: 1, Kind: PortInput}, {ID: "O", Aisle: 1, Kind: PortOutput}}}
		s, err := New("A", l, tm)
		if err != nil {
			t.Fatal(err)
		}
		from := Position{Aisle: 1, Level: rapid.IntRange(1, 4).Draw(t, "fromLevel"), Slot: rapid.IntRange(1, 6).Draw(t, "fromSlot"), Depth: 1}
		to := Position{Aisle: 1, Level: rapid.IntRange(1, 4).Draw(t, "toLevel"), Slot: rapid.IntRange(1, 6).Draw(t, "toSlot"), Depth: 1}
		if from == to {
			t.Skip("same slot")
		}
		if err := s.Seed(from, "C"); err != nil {
			t.Fatal(err)
		}
		j := Job{ID: "J", Kind: KindMove, ContainerID: "C", From: from, To: to}
		if err := s.Submit(j); err != nil {
			t.Fatal(err)
		}
		deeper := to
		if from.Level > to.Level {
			deeper = from
		}
		want := tm.Base + time.Duration(deeper.Level)*tm.PerLevel + time.Duration(deeper.Slot)*tm.PerSlot
		if want <= 0 {
			t.Skip("instant job")
		}
		if evs := s.Tick(want - time.Nanosecond); slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == EventJobDone }) {
			t.Fatalf("job done %v early (duration %v)", time.Nanosecond, want)
		}
		if evs := s.Tick(time.Nanosecond); !slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == EventJobDone && e.JobID == "J" }) {
			t.Fatalf("job not done after exactly %v: %+v", want, evs)
		}
		if got := s.Snapshot().Slots[to.String()]; got != "C" {
			t.Fatalf("container at %v is %q, want C", to, got)
		}
	})
}

func propJobOutcome(t *rapid.T, s *System, j Job) Event {
	t.Helper()
	if err := s.Submit(j); err != nil {
		t.Fatalf("Submit(%+v): %v", j, err)
	}
	for _, ev := range s.Tick(time.Hour) {
		if ev.JobID == j.ID && (ev.Kind == EventJobDone || ev.Kind == EventJobFailed) {
			return ev
		}
	}
	t.Fatalf("job %s ended in no event after an hour", j.ID)
	return Event{}
}

func propDoubleDeep(t *rapid.T) (*System, Position, Position) {
	l := Layout{Aisles: 1, Levels: 3, Slots: 4, DoubleDeep: true, Ports: []Port{{ID: "I", Aisle: 1, Kind: PortInput}, {ID: "O", Aisle: 1, Kind: PortOutput}}}
	s, err := New("A", l, Timing{Base: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	front := Position{Aisle: 1, Level: rapid.IntRange(1, 3).Draw(t, "level"), Slot: rapid.IntRange(1, 4).Draw(t, "slot"), Depth: 1}
	back := front
	back.Depth = 2
	if err := s.Seed(front, "F"); err != nil {
		t.Fatal(err)
	}
	if err := s.Seed(back, "B"); err != nil {
		t.Fatal(err)
	}
	return s, front, back
}

// TestDoubleDeepBlockingProp: in a double-deep rack a container at depth 2 can neither be retrieved
// nor moved, nor can a store go to depth 2, while depth 1 of the same slot is occupied: the job
// fails with POSITION_BLOCKED and changes nothing; once the front container is out, it works.
func TestDoubleDeepBlockingProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s, front, back := propDoubleDeep(t)
		blocked := []Job{{ID: "r", Kind: KindRetrieve, ContainerID: "B", From: back, Port: "O"}}
		if front.Level != 1 || front.Slot != 1 { // else the move target would be the occupied front slot itself
			blocked = append(blocked, Job{ID: "m", Kind: KindMove, ContainerID: "B", From: back, To: Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}})
		}
		for _, j := range blocked {
			if ev := propJobOutcome(t, s, j); ev.Kind != EventJobFailed || ev.Reason != ReasonPositionBlocked {
				t.Fatalf("%s of a blocked container: %+v", j.Kind, ev)
			}
			if v := s.Snapshot(); v.Slots[back.String()] != "B" || v.Slots[front.String()] != "F" {
				t.Fatalf("a blocked job changed the rack: %+v", v.Slots)
			}
		}
		if err := s.PlaceAtPort("I", "N"); err != nil {
			t.Fatal(err)
		}
		if ev := propJobOutcome(t, s, Job{ID: "s", Kind: KindStore, ContainerID: "N", Port: "I", To: back}); ev.Reason != ReasonPositionOccupied {
			t.Fatalf("a store onto the occupied back slot: %+v", ev)
		}
		propFrontThenBack(t, s, front, back)
	})
}

func propFrontThenBack(t *rapid.T, s *System, front, back Position) {
	t.Helper()
	if ev := propJobOutcome(t, s, Job{ID: "f", Kind: KindRetrieve, ContainerID: "F", From: front, Port: "O"}); ev.Kind != EventJobDone {
		t.Fatalf("retrieving the front container: %+v", ev)
	}
	if err := s.TakeFromPort("O", "F"); err != nil {
		t.Fatal(err)
	}
	if ev := propJobOutcome(t, s, Job{ID: "b", Kind: KindRetrieve, ContainerID: "B", From: back, Port: "O"}); ev.Kind != EventJobDone {
		t.Fatalf("retrieving the back container once the front is out: %+v", ev)
	}
	if got := s.Snapshot().Ports["O"]; got != "B" {
		t.Fatalf("output port holds %q, want B", got)
	}
}

// TestPortHandoffProp: a container at an output port can only be taken by its own id; a wrong id
// changes nothing, the right one empties the port, and a second take finds it empty.
func TestPortHandoffProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l := Layout{Aisles: 1, Levels: 1, Slots: 1, Ports: []Port{{ID: "I", Aisle: 1, Kind: PortInput}, {ID: "O", Aisle: 1, Kind: PortOutput}}}
		s, err := New("A", l, Timing{})
		if err != nil {
			t.Fatal(err)
		}
		pos := Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}
		id := rapid.StringN(1, 8, -1).Draw(t, "container")
		other := id + "x"
		if err := s.Seed(pos, id); err != nil {
			t.Fatal(err)
		}
		if ev := propJobOutcome(t, s, Job{ID: "r", Kind: KindRetrieve, ContainerID: id, From: pos, Port: "O"}); ev.Kind != EventJobDone {
			t.Fatalf("retrieve: %+v", ev)
		}
		requireReason(t, s.TakeFromPort("O", other), ReasonWrongContainer)
		if s.Snapshot().Ports["O"] != id {
			t.Fatal("a wrong take changed the port")
		}
		if err := s.TakeFromPort("O", id); err != nil {
			t.Fatalf("take: %v", err)
		}
		requireReason(t, s.TakeFromPort("O", id), ReasonPortEmpty)
	})
}
