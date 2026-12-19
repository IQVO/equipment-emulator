package simclock

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

// simModel is the model of the simulated clock: the start instant in UTC and the nanoseconds of
// simulated time that have passed, counted from the accepted (positive) advances only.
type simModel struct {
	c       *Sim
	start   time.Time
	elapsed int64
	cov     *modelCoverage
}

func (h *simModel) want() time.Time { return h.start.Add(time.Duration(h.elapsed)) }

// advance draws a step: zero, a nanosecond either way, or a big step forward or back.
func (h *simModel) advance(t *rapid.T) {
	d := time.Duration(rapid.OneOf(rapid.SampledFrom([]int64{0, 1, -1}), rapid.Int64Range(-1e12, 1e12)).Draw(t, "d"))
	got := h.c.Advance(d)
	switch {
	case d > 0:
		h.elapsed += int64(d)
		h.cov.hit("advance:forward")
	case d == 0:
		h.cov.hit("advance:zero")
	default:
		h.cov.hit("advance:backward-ignored")
	}
	if !got.Equal(h.want()) || got.Location() != time.UTC {
		t.Fatalf("Advance(%v) = %v, the model says %v (UTC)", d, got, h.want())
	}
}

func (h *simModel) now(t *rapid.T) {
	if got := h.c.Now(); !got.Equal(h.want()) {
		t.Fatalf("Now() = %v, the model says %v", got, h.want())
	}
}

// check: the clock reads the model's instant, in UTC, and never before the start.
func (h *simModel) check(t *rapid.T) {
	got := h.c.Now()
	if !got.Equal(h.want()) || got.Location() != time.UTC || got.Before(h.start) {
		t.Fatalf("clock at %v (%v), the model says %v", got, got.Location(), h.want())
	}
}

func runSimModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		zone := time.FixedZone("drawn", rapid.IntRange(-12, 14).Draw(t, "zoneHours")*3600)
		start := time.Unix(rapid.Int64Range(0, 4e9).Draw(t, "start"), rapid.Int64Range(0, 999999999).Draw(t, "nanos")).In(zone)
		h := &simModel{c: NewSim(start), start: start.UTC(), cov: cov}
		cov.repeat(t, map[string]func(*rapid.T){"advance": h.advance, "now": h.now}, h.check)
	})
}

// TestSimClockModelProp: against a model that only counts the positive steps, every Advance
// returns and every Now reads start + the sum of the positive steps, in UTC, whatever zone the
// start was given in; zero and negative steps change nothing.
func TestSimClockModelProp(t *testing.T) { runSimModel(t, nil) }

// TestSimClockModelPropCoverage: the generator steps forward, by zero and backwards.
func TestSimClockModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runSimModel(t, cov)
	cov.require(t, "advance:forward", "advance:zero", "advance:backward-ignored")
}
