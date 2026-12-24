package simclock

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestAdvanceMonotonicProp: after any sequence of Advance calls (negative ones included) the clock
// is exactly start + the sum of the positive durations, and never went backwards.
func TestAdvanceMonotonicProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		start := time.Unix(rapid.Int64Range(0, 4e9).Draw(t, "start"), 0)
		c := NewSim(start)
		want := start.UTC()
		prev := c.Now()
		for _, d := range rapid.SliceOfN(rapid.Int64Range(-1e12, 1e12), 0, 30).Draw(t, "steps") {
			got := c.Advance(time.Duration(d))
			if d > 0 {
				want = want.Add(time.Duration(d))
			}
			if got.Before(prev) || !got.Equal(want) || !c.Now().Equal(want) {
				t.Fatalf("Advance(%v): %v, want %v (previous %v)", time.Duration(d), got, want, prev)
			}
			prev = got
		}
		if c.Now().Location() != time.UTC {
			t.Fatalf("clock is not in UTC: %v", c.Now().Location())
		}
	})
}

// TestScaleProp: Scale is monotone in the real interval, never negative for a non-negative
// interval, zero for a non-positive speed, and the identity at speed 1.
func TestScaleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := time.Duration(rapid.Int64Range(0, 1e12).Draw(t, "a"))
		b := a + time.Duration(rapid.Int64Range(0, 1e12).Draw(t, "extra"))
		speed := rapid.Float64Range(-5, 100).Draw(t, "speed")
		if Scale(a, speed) > Scale(b, speed) || Scale(a, speed) < 0 {
			t.Fatalf("Scale not monotone or negative: Scale(%v,%v)=%v Scale(%v,%v)=%v", a, speed, Scale(a, speed), b, speed, Scale(b, speed))
		}
		if speed <= 0 && Scale(b, speed) != 0 {
			t.Fatalf("a frozen simulation advanced: Scale(%v,%v)=%v", b, speed, Scale(b, speed))
		}
		if Scale(b, 1) != b {
			t.Fatalf("Scale(%v, 1) = %v", b, Scale(b, 1))
		}
	})
}
