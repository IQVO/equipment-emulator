package engine

import (
	"context"
	"testing"
	"time"
)

// Ground truth for diagnosis (EE-F2, ADR 0008): for each fault the engine keeps
// when it was injected in simulated time, by what (a manual injection through
// the admin API or MCP, or a scenario step) and, once cleared, when.

func TestACauseRecordsWhenAndHowAFaultWasInjected(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	_ = e.Step(ctx, 10*time.Second)
	at := e.Now()
	if err := e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}); err != nil {
		t.Fatal(err)
	}
	got := e.Causes("R1")
	want := Cause{Fault: Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}, Active: true, InjectedAt: at,
		Source: Source{Kind: SourceManual, Via: ViaAdminAPI}}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("causes = %+v, want %+v", got, want)
	}
	if other := e.Causes("ASRS1"); len(other) != 0 {
		t.Fatalf("a cause leaked to another target: %+v", other)
	}
}

func TestAnMCPInjectionIsRecordedAsSuch(t *testing.T) {
	e, _ := configured(t)
	if _, err := e.ApplyFault(context.Background(), Fault{Kind: FaultAsrsUnit, Target: "ASRS1", Aisle: 1, Active: true}, false); err != nil {
		t.Fatal(err)
	}
	got := e.Causes("ASRS1")
	if len(got) != 1 || got[0].Source != (Source{Kind: SourceManual, Via: ViaMCP}) || got[0].Fault.Aisle != 1 {
		t.Fatalf("causes = %+v", got)
	}
}

func TestADryRunRecordsNoCause(t *testing.T) {
	e, _ := configured(t)
	if _, err := e.ApplyFault(context.Background(), Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}, true); err != nil {
		t.Fatal(err)
	}
	if got := e.Causes("R1"); len(got) != 0 {
		t.Fatalf("a dry run left a cause: %+v", got)
	}
}

func TestRepeatingAnInjectionKeepsTheOriginalCause(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true})
	first := e.Causes("R1")[0]
	_ = e.Step(ctx, time.Minute)
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}, false); err != nil {
		t.Fatal(err)
	}
	got := e.Causes("R1")
	if len(got) != 1 || got[0] != first {
		t.Fatalf("a repeated injection rewrote the ground truth: %+v, was %+v", got, first)
	}
}

func TestClearingKeepsTheCauseAsHistoryWithItsClearTime(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true})
	_ = e.Step(ctx, 20*time.Second)
	clearedAt := e.Now()
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1"}, false); err != nil {
		t.Fatal(err)
	}
	got := e.Causes("R1")
	if len(got) != 1 || got[0].Active || !got[0].ClearedAt.Equal(clearedAt) || got[0].ClearedBy != (Source{Kind: SourceManual, Via: ViaMCP}) {
		t.Fatalf("causes = %+v", got)
	}
	if !got[0].InjectedAt.Equal(clearedAt.Add(-20 * time.Second)) {
		t.Fatalf("injectedAt = %s", got[0].InjectedAt)
	}
	// injecting again is a new cause
	_ = e.Step(ctx, 5*time.Second)
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true})
	got = e.Causes("R1")
	if len(got) != 1 || !got[0].Active || !got[0].ClearedAt.IsZero() || !got[0].InjectedAt.Equal(e.Now()) {
		t.Fatalf("causes after a second injection = %+v", got)
	}
}

func TestClearingAFaultThatWasNeverInjectedRecordsNothing(t *testing.T) {
	e, _ := configured(t)
	_ = e.InjectFault(context.Background(), Fault{Kind: FaultRobotBlocked, Target: "R1"})
	if got := e.Causes("R1"); len(got) != 0 {
		t.Fatalf("causes = %+v", got)
	}
}

func TestACauseListsActiveFaultsFirstThenTheMostRecentlyInjected(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true})
	_ = e.Step(ctx, time.Second)
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotDisconnect, Target: "R1", Active: true})
	_ = e.Step(ctx, time.Second)
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBattery, Target: "R1", Value: 9, Active: true})
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1"}) // cleared: history
	got := e.Causes("R1")
	var kinds []FaultKind
	for _, c := range got {
		kinds = append(kinds, c.Fault.Kind)
	}
	want := []FaultKind{FaultRobotBattery, FaultRobotDisconnect, FaultRobotBlocked}
	if len(kinds) != 3 || kinds[0] != want[0] || kinds[1] != want[1] || kinds[2] != want[2] || got[2].Active {
		t.Fatalf("causes order = %v (%+v), want %v with the cleared one last", kinds, got, want)
	}
}

func TestANewBatteryValueIsANewCause(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBattery, Target: "R1", Value: 30, Active: true})
	_ = e.Step(ctx, 10*time.Second)
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBattery, Target: "R1", Value: 5, Active: true})
	got := e.Causes("R1")
	if len(got) != 1 || got[0].Fault.Value != 5 || !got[0].InjectedAt.Equal(e.Now()) {
		t.Fatalf("causes = %+v", got)
	}
}

func TestResetWorldForgetsTheCauses(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true})
	if _, err := e.ResetWorld(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := e.Causes("R1"); len(got) != 0 {
		t.Fatalf("causes after a reset = %+v", got)
	}
}

func TestCausesAreBoundedByTheFaultsTheWorldCanHold(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	for range 50 {
		_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true})
		_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1"})
		_ = e.Step(ctx, time.Second)
	}
	if got := e.Causes("R1"); len(got) != 1 {
		t.Fatalf("causes = %d, want the latest of each fault only", len(got))
	}
}
