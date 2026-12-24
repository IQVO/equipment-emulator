package simclock

import (
	"sort"
	"testing"

	"pgregory.net/rapid"
)

// modelCoverage counts, across one or more rapid.Check runs, which actions of a model-based
// test ran and which outcomes and states the model reached ("test your generators", Hughes
// section 4). A model test that never reaches the interesting states passes without testing
// anything. A nil *modelCoverage counts nothing, so the plain property and its coverage twin
// share one harness.
type modelCoverage struct {
	declared map[string]bool
	hits     map[string]int
}

func newModelCoverage() *modelCoverage {
	return &modelCoverage{declared: map[string]bool{}, hits: map[string]int{}}
}

// hit records one outcome or state label.
func (c *modelCoverage) hit(label string) {
	if c != nil {
		c.hits[label]++
	}
}

// repeat runs t.Repeat over actions with check as the invariant action ("") and records every
// action that ran.
func (c *modelCoverage) repeat(t *rapid.T, actions map[string]func(*rapid.T), check func(*rapid.T)) {
	wrapped := make(map[string]func(*rapid.T), len(actions)+1)
	for name, act := range actions {
		if c != nil {
			c.declared[name] = true
		}
		wrapped[name] = func(t *rapid.T) {
			act(t)
			c.hit("action:" + name)
		}
	}
	wrapped[""] = check
	t.Repeat(wrapped)
}

// require fails unless every declared action ran and every label was hit at least once.
func (c *modelCoverage) require(t *testing.T, labels ...string) {
	t.Helper()
	t.Logf("hits %v", c.hits)
	var missing []string
	for name := range c.declared {
		if c.hits["action:"+name] == 0 {
			missing = append(missing, "action:"+name)
		}
	}
	for _, l := range labels {
		if c.hits[l] == 0 {
			missing = append(missing, l)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("the generator never reached %v (hits %v)", missing, c.hits)
	}
}
