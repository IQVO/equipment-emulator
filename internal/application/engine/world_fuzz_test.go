package engine

import (
	"context"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// FuzzWorldYAML: any world file never panics the loader, the scenario compiler or the first
// minutes of simulation. A world that builds has one robot and one AS/RS per entry; a compiled
// scenario is in time order within the declared bounds.
func FuzzWorldYAML(f *testing.F) {
	f.Add([]byte("robots:\n  - {manufacturer: EMU, serialNumber: R1, speed: 1, actionSeconds: 1}\nasrs:\n  - id: A1\n    aisles: 1\n    levels: 1\n    slots: 1\n    ports:\n      - {id: IN1, aisle: 1, kind: INPUT, nodeId: n1}\n"))
	f.Add([]byte("robots:\n  - {manufacturer: EMU, serialNumber: R1, speed: .inf, drainPerMeter: .nan, actionSeconds: -1}\n"))
	f.Add([]byte("scenarios:\n  - name: s1\n    steps:\n      - {atSimSeconds: 1, kind: inject_fault, faultKind: ROBOT_BLOCKED, target: R1}\n"))
	f.Add([]byte("robots:\n  - {manufacturer: EMU, serialNumber: R1, speed: 1}\nscenarios:\n  - name: s2\n    settleSeconds: 5\n    steps:\n      - {atSimSeconds: 2, kind: inject_fault, faultKind: ROBOT_BLOCKED, target: R1}\n      - {atSimSeconds: 1, kind: clear_fault, faultKind: ROBOT_BLOCKED, target: R1}\n"))
	f.Add([]byte("a: &a [*a]\n"))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, data []byte) {
		var w World
		if err := yaml.Unmarshal(data, &w); err != nil {
			return
		}
		for _, a := range w.Asrs {
			if a.Aisles > 1000 {
				return // the loader builds one unit per aisle: a huge count is a memory request, not a parser input
			}
		}
		scs, scErr := w.CompileScenarios()
		if scErr == nil {
			checkCompiled(t, scs)
		}
		clock, robots, systems, nodes, err := w.Build(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			return
		}
		if scErr != nil {
			t.Fatalf("Build accepted a world whose scenarios do not compile: %v", scErr)
		}
		if len(robots) != len(w.Robots) || len(systems) != len(w.Asrs) {
			t.Fatalf("built %d robots, %d asrs from %d, %d", len(robots), len(systems), len(w.Robots), len(w.Asrs))
		}
		rec := &recorder{}
		e := New(clock, robots, systems, nodes, rec, rec)
		e.Configure(w, 1)
		for _, sc := range scs {
			_, _ = e.RunScenario(sc.Name, false)
			break
		}
		for i := 0; i < 3; i++ {
			_ = e.Step(context.Background(), 5*time.Second)
		}
		_, _ = e.ResetWorld(context.Background(), true)
	})
}

func checkCompiled(t *testing.T, scs []Scenario) {
	t.Helper()
	for _, sc := range scs {
		if len(sc.Steps) == 0 || len(sc.Steps) > MaxScenarioSteps || sc.SettleSeconds < 0 || sc.SettleSeconds > MaxSettleSeconds {
			t.Fatalf("scenario %q out of bounds: %d steps, settle %v", sc.Name, len(sc.Steps), sc.SettleSeconds)
		}
		last := 0.0
		for i, st := range sc.Steps {
			if st.AtSeconds < last || st.AtSeconds > MaxScenarioSeconds || st.Step != i+1 {
				t.Fatalf("scenario %q step %d at %v (previous %v)", sc.Name, st.Step, st.AtSeconds, last)
			}
			last = st.AtSeconds
		}
	}
}
