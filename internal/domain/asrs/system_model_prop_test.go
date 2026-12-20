package asrs

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// The model of one AS/RS as its PLC is specified (package doc, types.go): one unit per aisle runs
// its FIFO queue one job at a time, each job takes Base + PerLevel*level + PerSlot*slot of its
// deeper position, a job that cannot start fails with the documented reason, and a faulted unit
// is HELD with its time frozen. The model keeps an ABSOLUTE clock (each running job knows the
// instant it ends) where the System counts down the time remaining, so the two do not share
// their arithmetic.

type specUnit struct {
	queue   []Job
	cur     *Job
	doneAt  time.Duration // model clock instant the current job ends
	faulted bool
	state   UnitState
}

type asrsSpec struct {
	layout  Layout
	timing  Timing
	clock   time.Duration
	rack    map[Position]string
	port    map[string]string // port id -> container ("" = empty)
	kind    map[string]PortKind
	aisleOf map[string]int
	units   []*specUnit // index aisle-1
	seen    map[string]bool
	noRead  map[string]bool
}

func newAsrsSpec(l Layout, tm Timing) *asrsSpec {
	m := &asrsSpec{layout: l, timing: tm, rack: map[Position]string{}, port: map[string]string{},
		kind: map[string]PortKind{}, aisleOf: map[string]int{}, seen: map[string]bool{}, noRead: map[string]bool{}}
	for _, p := range l.Ports {
		m.port[p.ID], m.kind[p.ID], m.aisleOf[p.ID] = "", p.Kind, p.Aisle
	}
	for range l.Aisles {
		m.units = append(m.units, &specUnit{state: UnitIdle})
	}
	return m
}

func (m *asrsSpec) inRack(p Position) bool {
	depths := 1
	if m.layout.DoubleDeep {
		depths = 2
	}
	in := func(v, hi int) bool { return 1 <= v && v <= hi }
	return in(p.Aisle, m.layout.Aisles) && in(p.Level, m.layout.Levels) && in(p.Slot, m.layout.Slots) && in(p.Depth, depths)
}

// portFor is the refusal for a port of the wrong identity or kind, "" when it is fine.
func (m *asrsSpec) portFor(id string, want PortKind) string {
	k, ok := m.kind[id]
	switch {
	case !ok:
		return ReasonUnknownPort
	case k != want:
		return ReasonWrongPortKind
	}
	return ""
}

// submitRefusal predicts Submit's answer, in the documented order: duplicate id, port, position, aisle.
func (m *asrsSpec) submitRefusal(j Job) (aisle int, reason string) {
	if m.seen[j.ID] {
		return 0, ReasonDuplicateJob
	}
	portJob := func(want PortKind, pos Position) (int, string) {
		if r := m.portFor(j.Port, want); r != "" {
			return 0, r
		}
		if !m.inRack(pos) {
			return 0, ReasonInvalidPosition
		}
		if pos.Aisle != m.aisleOf[j.Port] {
			return 0, ReasonAisleMismatch
		}
		return pos.Aisle, ""
	}
	switch j.Kind {
	case KindStore:
		return portJob(PortInput, j.To)
	case KindRetrieve:
		return portJob(PortOutput, j.From)
	case KindMove:
		if !m.inRack(j.From) || !m.inRack(j.To) {
			return 0, ReasonInvalidPosition
		}
		if j.From.Aisle != j.To.Aisle {
			return 0, ReasonAisleMismatch
		}
		return j.From.Aisle, ""
	}
	return 0, ReasonInvalidPosition
}

func (m *asrsSpec) behind(p Position) bool {
	return p.Depth == 2 && m.rack[Position{Aisle: p.Aisle, Level: p.Level, Slot: p.Slot, Depth: 1}] != ""
}

// startRefusal is why a job cannot start now ("" = it can).
func (m *asrsSpec) startRefusal(j Job) string {
	type rule struct {
		broken bool
		reason string
	}
	var rules []rule
	switch j.Kind {
	case KindStore:
		rules = []rule{{m.port[j.Port] != j.ContainerID, ReasonContainerNotAtPort},
			{m.rack[j.To] != "", ReasonPositionOccupied}, {m.behind(j.To), ReasonPositionBlocked}}
	case KindRetrieve:
		rules = []rule{{m.rack[j.From] != j.ContainerID, ReasonContainerNotAtPosition},
			{m.behind(j.From), ReasonPositionBlocked}, {m.port[j.Port] != "", ReasonPortOccupied}}
	case KindMove:
		rules = []rule{{m.rack[j.From] != j.ContainerID, ReasonContainerNotAtPosition},
			{m.behind(j.From) || m.behind(j.To), ReasonPositionBlocked}, {m.rack[j.To] != "", ReasonPositionOccupied}}
	}
	for _, r := range rules {
		if r.broken {
			return r.reason
		}
	}
	return ""
}

func (m *asrsSpec) jobTime(j Job) time.Duration {
	deeper := j.To
	if j.Kind == KindRetrieve || (j.Kind == KindMove && j.From.Level > j.To.Level) {
		deeper = j.From
	}
	return m.timing.Base + time.Duration(deeper.Level)*m.timing.PerLevel + time.Duration(deeper.Slot)*m.timing.PerSlot
}

func (m *asrsSpec) become(u *specUnit, aisle int, st UnitState, evs []Event) []Event {
	if u.state == st {
		return evs
	}
	u.state = st
	return append(evs, Event{Kind: EventUnitState, UnitID: fmt.Sprintf("A%d", aisle), State: st})
}

// pickUp takes the job's container out of where it waits; land puts it where the job ends.
func (m *asrsSpec) pickUp(j Job) {
	if j.Kind == KindStore {
		m.port[j.Port] = ""
		return
	}
	delete(m.rack, j.From)
}

func (m *asrsSpec) land(j Job) []Event {
	evs := []Event{{Kind: EventJobDone, JobID: j.ID}}
	if j.Kind != KindRetrieve {
		m.rack[j.To] = j.ContainerID
		return evs
	}
	m.port[j.Port] = j.ContainerID
	read := j.ContainerID
	if m.noRead[j.Port] {
		read = ""
	}
	return append(evs, Event{Kind: EventPortArrival, PortID: j.Port, ContainerID: read})
}

// run moves one unit from the model clock to until.
func (m *asrsSpec) run(aisle int, until time.Duration, evs []Event) []Event {
	u := m.units[aisle-1]
	if u.faulted {
		if u.cur != nil {
			u.doneAt += until - m.clock // held: its time stands still
		}
		return m.become(u, aisle, UnitHeld, evs)
	}
	at := m.clock
	for {
		for u.cur == nil && len(u.queue) > 0 {
			j := u.queue[0]
			u.queue = u.queue[1:]
			if r := m.startRefusal(j); r != "" {
				evs = append(evs, Event{Kind: EventJobFailed, JobID: j.ID, Reason: r})
				continue
			}
			m.pickUp(j)
			u.cur, u.doneAt = &j, at+m.jobTime(j)
		}
		if u.cur == nil {
			return m.become(u, aisle, UnitIdle, evs)
		}
		evs = m.become(u, aisle, UnitExecute, evs)
		if u.doneAt > until {
			return evs
		}
		at = u.doneAt
		evs = append(evs, m.land(*u.cur)...)
		u.cur = nil
	}
}

func (m *asrsSpec) tick(dt time.Duration) []Event {
	var evs []Event
	until := m.clock + dt
	for a := 1; a <= m.layout.Aisles; a++ {
		evs = m.run(a, until, evs)
	}
	m.clock = until
	return evs
}

func (m *asrsSpec) view() View {
	v := View{ID: "ASRS", Slots: map[string]string{}, Ports: map[string]string{}}
	for p, c := range m.rack {
		v.Slots[p.String()] = c
	}
	for id, c := range m.port {
		v.Ports[id] = c
	}
	for i, u := range m.units {
		uv := UnitView{ID: fmt.Sprintf("A%d", i+1), State: u.state, Queued: len(u.queue)}
		if u.cur != nil {
			uv.CurrentJob = u.cur.ID
		}
		v.Units = append(v.Units, uv)
	}
	return v
}

// asrsHarness drives a System and the model side by side.
type asrsHarness struct {
	s   *System
	m   *asrsSpec
	cov *modelCoverage
	ids int
	// admitted counts containers that entered (seed, place) minus those that left (take); it is
	// kept by the harness, not by the model, so conservation is checked against both.
	admitted int
}

func newAsrsHarness(t *rapid.T, cov *modelCoverage) *asrsHarness {
	l := Layout{
		Aisles: rapid.IntRange(1, 2).Draw(t, "aisles"), Levels: rapid.IntRange(1, 2).Draw(t, "levels"),
		Slots: rapid.IntRange(1, 3).Draw(t, "slots"), DoubleDeep: rapid.Bool().Draw(t, "doubleDeep"),
	}
	for a := 1; a <= l.Aisles; a++ {
		l.Ports = append(l.Ports, Port{ID: fmt.Sprintf("I%d", a), Aisle: a, Kind: PortInput}, Port{ID: fmt.Sprintf("O%d", a), Aisle: a, Kind: PortOutput})
	}
	ms := func(name string, hi int) time.Duration {
		return time.Duration(rapid.SampledFrom([]int{0, 1, hi / 2, hi}).Draw(t, name)) * time.Millisecond
	}
	tm := Timing{Base: ms("baseMs", 2000), PerLevel: ms("perLevelMs", 500), PerSlot: ms("perSlotMs", 500)}
	s, err := New("ASRS", l, tm)
	if err != nil {
		t.Fatalf("New(%+v): %v", l, err)
	}
	return &asrsHarness{s: s, m: newAsrsSpec(l, tm), cov: cov}
}

func (h *asrsHarness) fresh(prefix string) string {
	h.ids++
	return fmt.Sprintf("%s%d", prefix, h.ids)
}

// expect compares an error with the model's prediction (want "" = accepted).
func (h *asrsHarness) expect(t *rapid.T, op string, err error, want string) bool {
	t.Helper()
	if want != "" {
		requireReason(t, err, want)
		h.cov.hit("refused:" + op + ":" + want)
		return false
	}
	if err != nil {
		t.Fatalf("%s: the model accepts it, the System refused: %v", op, err)
	}
	h.cov.hit("ok:" + op)
	return true
}

func (h *asrsHarness) aisle(t *rapid.T) int {
	return rapid.IntRange(1, h.m.layout.Aisles).Draw(t, "aisle")
}

// pos draws a rack position of the aisle; one in five has one coordinate just outside the rack.
func (h *asrsHarness) pos(t *rapid.T, aisle int) Position {
	l := h.m.layout
	depths := 1
	if l.DoubleDeep {
		depths = 2
	}
	p := Position{Aisle: aisle, Level: rapid.IntRange(1, l.Levels).Draw(t, "level"),
		Slot: rapid.IntRange(1, l.Slots).Draw(t, "slot"), Depth: rapid.IntRange(1, depths).Draw(t, "depth")}
	switch rapid.IntRange(0, 24).Draw(t, "posDefect") {
	case 0:
		p.Level = rapid.SampledFrom([]int{0, l.Levels + 1}).Draw(t, "badLevel")
	case 1:
		p.Slot = rapid.SampledFrom([]int{0, l.Slots + 1}).Draw(t, "badSlot")
	case 2:
		p.Depth = rapid.SampledFrom([]int{0, depths + 1}).Draw(t, "badDepth")
	case 3:
		p.Aisle = rapid.SampledFrom([]int{0, l.Aisles + 1}).Draw(t, "badAisle")
	case 4, 5:
		p.Aisle = aisle%l.Aisles + 1 // the other aisle (the same one when there is only one)
	}
	return p
}

// portID draws a port: mostly one of the aisle's own of the wanted kind, else its twin or a stranger.
func (h *asrsHarness) portID(t *rapid.T, aisle int, kind PortKind) string {
	own, twin := fmt.Sprintf("I%d", aisle), fmt.Sprintf("O%d", aisle)
	if kind == PortOutput {
		own, twin = twin, own
	}
	other := fmt.Sprintf("%s%d", own[:1], aisle%h.m.layout.Aisles+1)
	return rapid.SampledFrom([]string{own, own, own, own, own, twin, other, "NOPE"}).Draw(t, "port")
}

// container draws a container the aisle holds (rack or port), one in transit, or a ghost.
func (h *asrsHarness) container(t *rapid.T, aisle int) (string, Position) {
	var here []Position
	for p := range h.m.rack {
		if p.Aisle == aisle {
			here = append(here, p)
		}
	}
	slices.SortFunc(here, cmpPos)
	if len(here) > 0 && rapid.IntRange(0, 4).Draw(t, "known") > 0 {
		p := rapid.SampledFrom(here).Draw(t, "at")
		return h.m.rack[p], p
	}
	return "ghost", h.pos(t, aisle)
}

func cmpPos(a, b Position) int {
	for _, d := range [][2]int{{a.Aisle, b.Aisle}, {a.Level, b.Level}, {a.Slot, b.Slot}, {a.Depth, b.Depth}} {
		if d[0] != d[1] {
			return d[0] - d[1]
		}
	}
	return 0
}

// seed puts a container in the rack. A slot that the unit's RUNNING store or move is about to
// write is refused as POSITION_OCCUPIED: the job would overwrite the seed (PBT.md Observation 1, fixed).
func (h *asrsHarness) seed(t *rapid.T) {
	p := h.pos(t, h.aisle(t))
	if targets := h.m.claimedPositions(); len(targets) > 0 && rapid.IntRange(0, 2).Draw(t, "seedTarget") == 0 {
		p = rapid.SampledFrom(targets).Draw(t, "target") // aim at a slot a running job is about to write
	}
	h.doSeed(t, p, h.fresh("C"))
}

// claimedPositions are the slots the running stores and moves write when they finish.
func (m *asrsSpec) claimedPositions() []Position {
	var out []Position
	for _, u := range m.units {
		if u.cur != nil && u.cur.Kind != KindRetrieve {
			out = append(out, u.cur.To)
		}
	}
	return out
}

// claimed reports whether the unit's running store or move writes p when it finishes.
func (m *asrsSpec) claimed(p Position) bool {
	if p.Aisle < 1 || p.Aisle > len(m.units) {
		return false
	}
	cur := m.units[p.Aisle-1].cur
	return cur != nil && cur.Kind != KindRetrieve && cur.To == p
}

func (h *asrsHarness) doSeed(t *rapid.T, p Position, c string) {
	want := ""
	switch {
	case !h.m.inRack(p):
		want = ReasonInvalidPosition
	case h.m.rack[p] != "" || h.m.claimed(p):
		want = ReasonPositionOccupied
		if h.m.rack[p] == "" {
			h.cov.hit("refused:seed:claimed")
		}
	}
	if h.expect(t, "seed", h.s.Seed(p, c), want) {
		h.m.rack[p] = c
		h.admitted++
	}
}

func (h *asrsHarness) place(t *rapid.T) {
	h.doPlace(t, h.portID(t, h.aisle(t), PortInput), h.fresh("C"))
}

func (h *asrsHarness) doPlace(t *rapid.T, port, c string) {
	want := h.m.portFor(port, PortInput)
	if want == "" && h.m.port[port] != "" {
		want = ReasonPortOccupied
	}
	if h.expect(t, "place", h.s.PlaceAtPort(port, c), want) {
		h.m.port[port] = c
		h.admitted++
	}
}

func (h *asrsHarness) take(t *rapid.T) {
	port := h.portID(t, h.aisle(t), PortOutput)
	asked := h.m.port[port]
	if asked == "" || rapid.IntRange(0, 3).Draw(t, "wrongContainer") == 0 {
		asked = rapid.SampledFrom([]string{"stranger", asked + "x"}).Draw(t, "asked")
	}
	h.doTake(t, port, asked)
}

func (h *asrsHarness) doTake(t *rapid.T, port, asked string) {
	want := h.m.portFor(port, PortOutput)
	switch {
	case want != "":
	case h.m.port[port] == "":
		want = ReasonPortEmpty
	case h.m.port[port] != asked:
		want = ReasonWrongContainer
	}
	if h.expect(t, "take", h.s.TakeFromPort(port, asked), want) {
		h.m.port[port] = ""
		h.admitted--
	}
}

// submit offers a job drawn from what the model holds, so most of them can run; the model
// predicts the answer whatever was drawn.
func (h *asrsHarness) submit(t *rapid.T) {
	a := h.aisle(t)
	j := Job{ID: h.fresh("J"), Kind: rapid.SampledFrom([]JobKind{KindStore, KindRetrieve, KindMove, KindStore, KindRetrieve, KindMove, "DANCE"}).Draw(t, "kind")}
	if len(h.m.seen) > 0 && rapid.IntRange(0, 9).Draw(t, "duplicate") == 0 {
		j.ID = rapid.SampledFrom(sortedKeys(h.m.seen)).Draw(t, "reusedId")
	}
	switch j.Kind {
	case KindStore:
		j.Port, j.To = h.portID(t, a, PortInput), h.pos(t, a)
		j.ContainerID = h.m.port[j.Port]
		if j.ContainerID == "" || rapid.IntRange(0, 5).Draw(t, "stranger") == 0 {
			j.ContainerID = "stranger"
		}
	case KindRetrieve:
		j.ContainerID, j.From = h.container(t, a)
		j.Port = h.portID(t, a, PortOutput)
	default:
		j.ContainerID, j.From = h.container(t, a)
		j.To = h.pos(t, a)
	}
	h.doSubmit(t, j)
}

func (h *asrsHarness) doSubmit(t *rapid.T, j Job) {
	at, want := h.m.submitRefusal(j)
	if h.expect(t, "submit", h.s.Submit(j), want) {
		h.m.seen[j.ID] = true
		u := h.m.units[at-1]
		u.queue = append(u.queue, j)
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (h *asrsHarness) cancel(t *rapid.T) {
	var queued, running []string
	for _, u := range h.m.units {
		for _, j := range u.queue {
			queued = append(queued, j.ID)
		}
		if u.cur != nil {
			running = append(running, u.cur.ID)
		}
	}
	pool := append(append(append([]string{"nobody"}, sortedKeys(h.m.seen)...), queued...), running...)
	id := rapid.SampledFrom(pool).Draw(t, "cancelId")
	want := ReasonUnknownJob
	switch {
	case slices.Contains(running, id):
		want = ReasonJobRunning
	case slices.Contains(queued, id):
		want = ""
	}
	if h.expect(t, "cancel", h.s.Cancel(id), want) {
		for _, u := range h.m.units {
			u.queue = slices.DeleteFunc(u.queue, func(j Job) bool { return j.ID == id })
		}
	}
}

func (h *asrsHarness) fault(t *rapid.T) {
	a := rapid.IntRange(0, h.m.layout.Aisles+1).Draw(t, "faultAisle")
	on := rapid.IntRange(0, 3).Draw(t, "faultOn") == 0
	want := ""
	if a < 1 || a > h.m.layout.Aisles {
		want = ReasonInvalidPosition
	}
	if h.expect(t, "fault", h.s.SetUnitFault(a, on), want) {
		h.m.units[a-1].faulted = on
	}
}

func (h *asrsHarness) noRead(t *rapid.T) {
	port := h.portID(t, h.aisle(t), PortOutput)
	on := rapid.Bool().Draw(t, "noReadOn")
	if h.expect(t, "noRead", h.s.SetNoRead(port, on), h.m.portFor(port, PortOutput)) {
		h.m.noRead[port] = on
	}
}

// tick advances time by a drawn amount; half the draws land exactly on, or a nanosecond short
// of, the end of a running job.
func (h *asrsHarness) tick(t *rapid.T) {
	choices := []time.Duration{0, time.Duration(rapid.IntRange(1, 4000).Draw(t, "dtMs")) * time.Millisecond}
	for _, u := range h.m.units {
		if u.cur != nil && !u.faulted {
			left := u.doneAt - h.m.clock
			choices = append(choices, left, left, max(left-1, 0))
		}
	}
	h.doTick(t, rapid.SampledFrom(choices).Draw(t, "dt"))
}

func (h *asrsHarness) doTick(t *rapid.T, dt time.Duration) {
	want := h.m.tick(dt)
	got := h.s.Tick(dt)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tick(%v):\n got  %+v\n want %+v", dt, got, want)
	}
	for _, ev := range got {
		h.cov.hit(eventLabel(ev))
	}
}

// advance runs the next command of the happy path of one aisle, through the same checked
// helpers: finish the running job, take what waits at the output port (now and then with the
// wrong id), retrieve a stored container, store what waits at the input port, or place one.
// Without it, uniform draws seldom get a container all the way round.
func (h *asrsHarness) advance(t *rapid.T) {
	a := h.aisle(t)
	u := h.m.units[a-1]
	in, out := fmt.Sprintf("I%d", a), fmt.Sprintf("O%d", a)
	stored, at := h.container(t, a)
	switch {
	case u.cur != nil && !u.faulted:
		h.doTick(t, u.doneAt-h.m.clock)
	case len(u.queue) > 0 && !u.faulted:
		h.doTick(t, 0)
	case h.m.port[out] != "" && (stored == "ghost" || rapid.IntRange(0, 2).Draw(t, "takeFirst") > 0):
		asked := h.m.port[out]
		if rapid.IntRange(0, 3).Draw(t, "wrongTake") == 0 {
			asked = "stranger"
		}
		h.doTake(t, out, asked)
	case stored != "ghost" && rapid.Bool().Draw(t, "retrieveNow"):
		to := h.pos(t, a)
		if rapid.IntRange(0, 3).Draw(t, "otherLevel") > 0 { // a move up or down: the timing depends on its direction
			to.Level = at.Level%h.m.layout.Levels + 1
		}
		h.doSubmit(t, Job{ID: h.fresh("J"), Kind: rapid.SampledFrom([]JobKind{KindRetrieve, KindMove}).Draw(t, "storedKind"),
			ContainerID: stored, From: at, Port: out, To: to})
	case h.m.port[in] != "":
		h.doSubmit(t, Job{ID: h.fresh("J"), Kind: KindStore, ContainerID: h.m.port[in], Port: in, To: h.pos(t, a)})
	default:
		h.doPlace(t, in, h.fresh("C"))
	}
}

func eventLabel(ev Event) string {
	switch ev.Kind {
	case EventJobFailed:
		return "failed:" + ev.Reason
	case EventUnitState:
		return "unit:" + string(ev.State)
	case EventPortArrival:
		if ev.ContainerID == "" {
			return "arrival:no-read"
		}
		return "arrival:read"
	}
	return "done"
}

// observe is the STATE_REQUEST answer: every unit's state, aisle by aisle.
func (h *asrsHarness) observe(t *rapid.T) {
	var want []Event
	for i, u := range h.m.units {
		want = append(want, Event{Kind: EventUnitState, UnitID: fmt.Sprintf("A%d", i+1), State: u.state})
	}
	if got := h.s.UnitStates(); !reflect.DeepEqual(got, want) {
		t.Fatalf("UnitStates() = %+v, want %+v", got, want)
	}
}

// check: the System's view is the model's, and every container is in exactly one place.
func (h *asrsHarness) check(t *rapid.T) {
	got := h.s.Snapshot()
	if want := h.m.view(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Snapshot:\n got  %+v\n want %+v", got, want)
	}
	where := map[string]string{}
	place := func(c, at string) {
		if c == "" {
			return
		}
		if prev, dup := where[c]; dup {
			t.Fatalf("container %s is at %s and at %s", c, prev, at)
		}
		where[c] = at
	}
	for p, c := range got.Slots {
		place(c, p)
	}
	for p, c := range got.Ports {
		place(c, p)
	}
	for _, u := range h.m.units {
		if u.cur != nil {
			place(u.cur.ContainerID, "unit")
		}
	}
	if len(where) != h.admitted {
		t.Fatalf("%d containers in the AS/RS, %d entered and did not leave", len(where), h.admitted)
	}
	for _, u := range got.Units {
		h.cov.hit("state:" + string(u.State))
	}
}

func runAsrsModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newAsrsHarness(t, cov)
		cov.repeat(t, map[string]func(*rapid.T){
			"seed": h.seed, "place": h.place, "take": h.take, "submit": h.submit, "submit2": h.submit,
			"advance": h.advance, "advance2": h.advance, "advance3": h.advance,
			"cancel": h.cancel, "fault": h.fault, "noRead": h.noRead, "tick": h.tick, "tick2": h.tick, "observe": h.observe,
		}, h.check)
	})
}

// TestSystemModelProp: the System answers every command (seed, place, take, submit, cancel, unit
// fault, no-read, tick, state request) exactly as the model of its PLC predicts: the same
// refusal reason (errors.As + reason) and nothing changed on a refusal, the very same events in
// the same order on every tick, the same view of rack, ports and units after every step, and
// every container in exactly one place.
func TestSystemModelProp(t *testing.T) { runAsrsModel(t, nil) }

// TestSystemModelPropCoverage: across three pooled runs the generator drives every command,
// every refusal reason, every job outcome and every unit state.
func TestSystemModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		runAsrsModel(t, cov)
	}
	cov.require(t,
		"ok:seed", "refused:seed:"+ReasonInvalidPosition, "refused:seed:"+ReasonPositionOccupied, "refused:seed:claimed",
		"ok:place", "refused:place:"+ReasonPortOccupied, "refused:place:"+ReasonWrongPortKind, "refused:place:"+ReasonUnknownPort,
		"ok:take", "refused:take:"+ReasonPortEmpty, "refused:take:"+ReasonWrongContainer, "refused:take:"+ReasonWrongPortKind,
		"ok:submit", "refused:submit:"+ReasonDuplicateJob, "refused:submit:"+ReasonUnknownPort, "refused:submit:"+ReasonWrongPortKind,
		"refused:submit:"+ReasonInvalidPosition, "refused:submit:"+ReasonAisleMismatch,
		"ok:cancel", "refused:cancel:"+ReasonJobRunning, "refused:cancel:"+ReasonUnknownJob,
		"ok:fault", "refused:fault:"+ReasonInvalidPosition, "ok:noRead", "refused:noRead:"+ReasonWrongPortKind,
		"done", "arrival:read", "arrival:no-read",
		"failed:"+ReasonContainerNotAtPort, "failed:"+ReasonPositionOccupied, "failed:"+ReasonPositionBlocked,
		"failed:"+ReasonContainerNotAtPosition, "failed:"+ReasonPortOccupied,
		"unit:"+string(UnitExecute), "unit:"+string(UnitHeld), "unit:"+string(UnitIdle),
		"state:"+string(UnitExecute), "state:"+string(UnitHeld))
}
