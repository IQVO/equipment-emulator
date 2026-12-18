package asrs

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// systemModel drives one System through seeding, ports, jobs, faults and time, and checks
// that containers are conserved, every accepted job ends exactly once, and refusals carry the
// documented reason.
type systemModel struct {
	s      *System
	layout Layout

	containers int            // seeded + placed - taken: what the system must hold in total
	n          int            // id counter
	jobs       map[string]Job // accepted jobs not yet done, failed or cancelled
	ended      map[string]bool
	cancelled  map[string]bool
	seeded     []Position
}

func newSystemModel(t *rapid.T) *systemModel {
	l := Layout{
		Aisles: rapid.IntRange(1, 3).Draw(t, "aisles"), Levels: rapid.IntRange(1, 3).Draw(t, "levels"),
		Slots: rapid.IntRange(1, 4).Draw(t, "slots"), DoubleDeep: rapid.Bool().Draw(t, "doubleDeep"),
	}
	for a := 1; a <= l.Aisles; a++ {
		l.Ports = append(l.Ports, Port{ID: fmt.Sprintf("I%d", a), Aisle: a, Kind: PortInput}, Port{ID: fmt.Sprintf("O%d", a), Aisle: a, Kind: PortOutput})
	}
	tm := Timing{
		Base:     time.Duration(rapid.IntRange(0, 3000).Draw(t, "baseMs")) * time.Millisecond,
		PerLevel: time.Duration(rapid.IntRange(0, 500).Draw(t, "perLevelMs")) * time.Millisecond,
		PerSlot:  time.Duration(rapid.IntRange(0, 500).Draw(t, "perSlotMs")) * time.Millisecond,
	}
	s, err := New("ASRS", l, tm)
	if err != nil {
		t.Fatalf("New(%+v): %v", l, err)
	}
	return &systemModel{s: s, layout: l, jobs: map[string]Job{}, ended: map[string]bool{}, cancelled: map[string]bool{}}
}

func (h *systemModel) id(prefix string) string {
	h.n++
	return fmt.Sprintf("%s%d", prefix, h.n)
}

func (h *systemModel) drawPos(t *rapid.T, aisle int) Position {
	depth := 1
	if h.layout.DoubleDeep {
		depth = rapid.IntRange(1, 2).Draw(t, "depth")
	}
	return Position{Aisle: aisle, Level: rapid.IntRange(1, h.layout.Levels).Draw(t, "level"), Slot: rapid.IntRange(1, h.layout.Slots).Draw(t, "slot"), Depth: depth}
}

func (h *systemModel) drawAisle(t *rapid.T) int {
	return rapid.IntRange(1, h.layout.Aisles).Draw(t, "aisle")
}

func requireReason(t *rapid.T, err error, want string) {
	t.Helper()
	var re *RejectError
	if !errors.As(err, &re) || re.Reason != want {
		t.Fatalf("got error %v, want reason %s", err, want)
	}
}

// inflight lists the jobs the units are executing now.
func (h *systemModel) inflight() []Job {
	var out []Job
	for _, u := range h.s.Snapshot().Units {
		if u.CurrentJob != "" {
			out = append(out, h.jobs[u.CurrentJob])
		}
	}
	return out
}

// seed places a container in the rack. A slot an executing job is about to write is left alone: the
// job would overwrite the seed (an admin action racing a move, see PBT.md).
func (h *systemModel) seed(t *rapid.T) {
	p := h.drawPos(t, h.drawAisle(t))
	for _, j := range h.inflight() {
		if j.Kind != KindRetrieve && j.To == p {
			t.Skip("an executing job writes this slot")
		}
	}
	occupied := h.s.Snapshot().Slots[p.String()] != ""
	err := h.s.Seed(p, h.id("C"))
	if occupied {
		requireReason(t, err, ReasonPositionOccupied)
		return
	}
	if err != nil {
		t.Fatalf("Seed(%v) into an empty slot: %v", p, err)
	}
	h.containers++
	h.seeded = append(h.seeded, p)
}

func (h *systemModel) seedInvalid(t *rapid.T) {
	p := h.drawPos(t, h.drawAisle(t))
	switch rapid.IntRange(0, 4).Draw(t, "defect") {
	case 0:
		p.Aisle = 0
	case 1:
		p.Level = h.layout.Levels + 1
	case 2:
		p.Slot = 0
	case 3:
		p.Depth = 3
	default:
		p.Aisle = h.layout.Aisles + 1
	}
	requireReason(t, h.s.Seed(p, h.id("C")), ReasonInvalidPosition)
}

func (h *systemModel) place(t *rapid.T) {
	port := fmt.Sprintf("I%d", h.drawAisle(t))
	occupied := h.s.Snapshot().Ports[port] != ""
	err := h.s.PlaceAtPort(port, h.id("C"))
	if occupied {
		requireReason(t, err, ReasonPortOccupied)
		return
	}
	if err != nil {
		t.Fatalf("PlaceAtPort(%s): %v", port, err)
	}
	h.containers++
}

func (h *systemModel) placeWrongKind(t *rapid.T) {
	requireReason(t, h.s.PlaceAtPort(fmt.Sprintf("O%d", h.drawAisle(t)), "X"), ReasonWrongPortKind)
	requireReason(t, h.s.PlaceAtPort("NOPE", "X"), ReasonUnknownPort)
	requireReason(t, h.s.TakeFromPort(fmt.Sprintf("I%d", h.drawAisle(t)), "X"), ReasonWrongPortKind)
}

func (h *systemModel) take(t *rapid.T) {
	port := fmt.Sprintf("O%d", h.drawAisle(t))
	have := h.s.Snapshot().Ports[port]
	asked := have
	if rapid.Bool().Draw(t, "wrongContainer") {
		asked = "other"
	}
	err := h.s.TakeFromPort(port, asked)
	switch {
	case have == "":
		requireReason(t, err, ReasonPortEmpty)
	case asked != have:
		requireReason(t, err, ReasonWrongContainer)
	case err != nil:
		t.Fatalf("TakeFromPort(%s, %s): %v", port, asked, err)
	default:
		h.containers--
	}
}

// containerAtInput returns the container waiting on an input port of the aisle, or a stranger.
func (h *systemModel) containerAtInput(aisle int) string {
	if c := h.s.Snapshot().Ports[fmt.Sprintf("I%d", aisle)]; c != "" {
		return c
	}
	return "stranger"
}

func (h *systemModel) drawContainerPos(t *rapid.T, aisle int) (string, Position) {
	snap := h.s.Snapshot()
	var here []Position
	for _, p := range h.seeded {
		if p.Aisle == aisle && snap.Slots[p.String()] != "" {
			here = append(here, p)
		}
	}
	if len(here) > 0 && rapid.IntRange(0, 5).Draw(t, "pickSeeded") > 0 {
		p := rapid.SampledFrom(here).Draw(t, "seededPos")
		return snap.Slots[p.String()], p
	}
	return "ghost", h.drawPos(t, aisle)
}

// submit queues a job with at most one defect, whose refusal reason is known.
func (h *systemModel) submit(t *rapid.T) {
	aisle := h.drawAisle(t)
	kind := rapid.SampledFrom([]JobKind{KindStore, KindRetrieve, KindMove}).Draw(t, "kind")
	j := Job{ID: h.id("J"), Kind: kind}
	switch kind {
	case KindStore:
		j.ContainerID, j.Port, j.To = h.containerAtInput(aisle), fmt.Sprintf("I%d", aisle), h.drawPos(t, aisle)
	case KindRetrieve:
		j.ContainerID, j.From = h.drawContainerPos(t, aisle)
		j.Port = fmt.Sprintf("O%d", aisle)
	default:
		j.ContainerID, j.From = h.drawContainerPos(t, aisle)
		j.To = h.drawPos(t, aisle)
	}
	want := h.applyDefect(t, &j)
	err := h.s.Submit(j)
	if want != "" {
		requireReason(t, err, want)
		return
	}
	if err != nil {
		t.Fatalf("Submit of a valid %s job %+v: %v", kind, j, err)
	}
	h.jobs[j.ID] = j
}

// applyDefect breaks one thing about the job and returns the reason the PLC must give ("" = none).
func (h *systemModel) applyDefect(t *rapid.T, j *Job) string {
	switch rapid.IntRange(0, 6).Draw(t, "defect") {
	case 1:
		if j.Kind == KindMove {
			j.To.Aisle = h.layout.Aisles + 1
			return ReasonInvalidPosition
		}
		j.Port = "NOPE"
		return ReasonUnknownPort
	case 2:
		if j.Kind == KindMove {
			j.To.Level = 0
			return ReasonInvalidPosition
		}
		j.Port = map[JobKind]string{KindStore: fmt.Sprintf("O%d", j.To.Aisle), KindRetrieve: fmt.Sprintf("I%d", j.From.Aisle)}[j.Kind]
		return ReasonWrongPortKind
	case 3:
		if j.Kind == KindMove {
			j.To.Aisle = h.layout.Aisles + 1
			return ReasonInvalidPosition
		}
		return h.aisleMismatch(j)
	case 4:
		for id := range h.jobs {
			j.ID = id
			return ReasonDuplicateJob
		}
	}
	return ""
}

func (h *systemModel) aisleMismatch(j *Job) string {
	if h.layout.Aisles < 2 {
		return ""
	}
	if j.Kind == KindStore {
		j.To.Aisle = j.To.Aisle%h.layout.Aisles + 1
	} else {
		j.From.Aisle = j.From.Aisle%h.layout.Aisles + 1
	}
	return ReasonAisleMismatch
}

// fillInput puts a container on the input port when it is empty.
func (h *systemModel) fillInput(t *rapid.T, in string) {
	if h.s.Snapshot().Ports[in] != "" {
		return
	}
	if err := h.s.PlaceAtPort(in, h.id("C")); err != nil {
		t.Fatalf("PlaceAtPort(%s) on an empty port: %v", in, err)
	}
	h.containers++
}

// flow submits a job that has a fair chance to succeed: a container waits on the input port (or sits
// in the rack) and the job names it.
func (h *systemModel) flow(t *rapid.T) {
	aisle := h.drawAisle(t)
	in := fmt.Sprintf("I%d", aisle)
	j := Job{ID: h.id("J"), Kind: rapid.SampledFrom([]JobKind{KindStore, KindRetrieve, KindMove}).Draw(t, "flowKind")}
	if j.Kind == KindStore {
		h.fillInput(t, in)
		j.ContainerID, j.Port, j.To = h.s.Snapshot().Ports[in], in, h.drawPos(t, aisle)
	} else {
		c, from := h.drawContainerPos(t, aisle)
		if c == "ghost" {
			t.Skip("nothing in this aisle")
		}
		j.ContainerID, j.From, j.Port, j.To = c, from, fmt.Sprintf("O%d", aisle), h.drawPos(t, aisle)
	}
	if err := h.s.Submit(j); err != nil {
		t.Fatalf("Submit of a valid %s job %+v: %v", j.Kind, j, err)
	}
	h.jobs[j.ID] = j
}

func (h *systemModel) cancel(t *rapid.T) {
	if len(h.jobs) == 0 {
		t.Skip("no job")
	}
	ids := make([]string, 0, len(h.jobs))
	for id := range h.jobs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	id := rapid.SampledFrom(ids).Draw(t, "job")
	running := false
	for _, u := range h.s.Snapshot().Units {
		running = running || u.CurrentJob == id
	}
	err := h.s.Cancel(id)
	if running {
		requireReason(t, err, ReasonJobRunning)
		return
	}
	if err != nil {
		t.Fatalf("Cancel of queued job %s: %v", id, err)
	}
	delete(h.jobs, id)
	h.cancelled[id] = true
	requireReason(t, h.s.Cancel(id), ReasonUnknownJob) // a second cancel finds nothing
}

func (h *systemModel) fault(t *rapid.T) {
	if err := h.s.SetUnitFault(h.drawAisle(t), rapid.Bool().Draw(t, "on")); err != nil {
		t.Fatalf("SetUnitFault: %v", err)
	}
	requireReason(t, h.s.SetUnitFault(h.layout.Aisles+1, true), ReasonInvalidPosition)
}

func (h *systemModel) noRead(t *rapid.T) {
	if err := h.s.SetNoRead(fmt.Sprintf("O%d", h.drawAisle(t)), rapid.Bool().Draw(t, "on")); err != nil {
		t.Fatalf("SetNoRead: %v", err)
	}
	requireReason(t, h.s.SetNoRead(fmt.Sprintf("I%d", h.drawAisle(t)), true), ReasonWrongPortKind)
}

var failReasons = []string{ReasonContainerNotAtPort, ReasonPositionOccupied, ReasonPositionBlocked, ReasonContainerNotAtPosition, ReasonPortOccupied}

func (h *systemModel) tick(t *rapid.T) {
	dt := time.Duration(rapid.IntRange(0, 6000).Draw(t, "dtMs")) * time.Millisecond
	faulted := map[string]bool{}
	for a := 1; a <= h.layout.Aisles; a++ {
		faulted[fmt.Sprintf("A%d", a)] = h.s.units[a].faulted
	}
	for _, ev := range h.s.Tick(dt) {
		h.event(t, ev)
	}
	for _, u := range h.s.Snapshot().Units {
		h.checkUnit(t, u, faulted[u.ID])
	}
}

func (h *systemModel) event(t *rapid.T, ev Event) {
	switch ev.Kind {
	case EventJobDone, EventJobFailed:
		if _, ok := h.jobs[ev.JobID]; !ok {
			t.Fatalf("%s for job %q that is not active (ended=%v cancelled=%v)", ev.Kind, ev.JobID, h.ended[ev.JobID], h.cancelled[ev.JobID])
		}
		if ev.Kind == EventJobFailed && !slices.Contains(failReasons, ev.Reason) {
			t.Fatalf("job %s failed with unexpected reason %q", ev.JobID, ev.Reason)
		}
		delete(h.jobs, ev.JobID)
		h.ended[ev.JobID] = true
	case EventPortArrival:
		if _, ok := h.s.portDef[ev.PortID]; !ok {
			t.Fatalf("arrival at unknown port %q", ev.PortID)
		}
	}
}

// checkUnit: after a tick a healthy unit is EXECUTE exactly while it has a current job, IDLE only
// with nothing queued; a faulted one is HELD.
func (h *systemModel) checkUnit(t *rapid.T, u UnitView, faulted bool) {
	switch {
	case faulted && u.State != UnitHeld:
		t.Fatalf("faulted unit %s is %s", u.ID, u.State)
	case faulted:
	case u.State == UnitIdle && (u.CurrentJob != "" || u.Queued != 0):
		t.Fatalf("idle unit %s still has work: %+v", u.ID, u)
	case u.State == UnitExecute && u.CurrentJob == "":
		t.Fatalf("executing unit %s has no job: %+v", u.ID, u)
	case u.State == UnitHeld:
		t.Fatalf("unit %s is held without a fault", u.ID)
	}
}

// check holds after every action.
func (h *systemModel) check(t *rapid.T) {
	snap := h.s.Snapshot()
	seen := map[string]string{}
	count := 0
	note := func(c, where string) {
		if c == "" {
			return
		}
		count++
		if prev, dup := seen[c]; dup {
			t.Fatalf("container %s is in %s and in %s", c, prev, where)
		}
		seen[c] = where
	}
	for p, c := range snap.Slots {
		note(c, "slot "+p)
	}
	for p, c := range snap.Ports {
		note(c, "port "+p)
	}
	running := 0
	queued := 0
	for _, u := range snap.Units {
		queued += u.Queued
		if u.CurrentJob != "" {
			running++
		}
	}
	if count+running != h.containers {
		t.Fatalf("containers: %d at rest + %d in transit != %d seeded/placed minus taken\n%+v", count, running, h.containers, snap)
	}
	if len(h.jobs) != queued+running {
		t.Fatalf("%d accepted jobs unfinished but %d queued + %d running", len(h.jobs), queued, running)
	}
}

// TestSystemModelProp: containers are conserved (seeded + placed - taken = at rest + in transit,
// each id in one place), every accepted job ends once (done, failed or cancelled), refusals carry
// the documented reason, and the units' states follow their work and faults.
func TestSystemModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := newSystemModel(t)
		t.Repeat(map[string]func(*rapid.T){
			"seed": h.seed, "seedInvalid": h.seedInvalid, "place": h.place, "placeWrongKind": h.placeWrongKind,
			"take": h.take, "submit": h.submit, "flow": h.flow, "flow2": h.flow, "cancel": h.cancel, "fault": h.fault, "noRead": h.noRead,
			"tick": h.tick, "": h.check,
		})
	})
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
