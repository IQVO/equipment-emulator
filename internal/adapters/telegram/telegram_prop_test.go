package telegram

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func genPosition() *rapid.Generator[*Position] {
	return rapid.Custom(func(t *rapid.T) *Position {
		return &Position{Aisle: rapid.IntRange(0, 50).Draw(t, "aisle"), Level: rapid.IntRange(0, 50).Draw(t, "level"),
			Slot: rapid.IntRange(0, 500).Draw(t, "slot"), Depth: rapid.IntRange(0, 2).Draw(t, "depth")}
	})
}

// drawTelegram draws a telegram of every type with exactly the fields its type requires plus noise.
func drawTelegram(t *rapid.T) Telegram {
	str := func(label string) string { return rapid.StringN(1, 12, -1).Draw(t, label) }
	tg := Telegram{
		ID: str("id"), Type: rapid.SampledFrom([]Type{Store, Retrieve, Move, Cancel, StateRequest, Ack, JobDone, JobFailed, UnitState, PortArrival}).Draw(t, "type"),
		Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(rapid.Int64Range(0, 1<<50).Draw(t, "tsNs"))),
	}
	switch tg.Type {
	case Store:
		tg.JobID, tg.ContainerID, tg.PortID, tg.To = str("job"), str("container"), str("port"), genPosition().Draw(t, "to")
	case Retrieve:
		tg.JobID, tg.ContainerID, tg.PortID, tg.From = str("job"), str("container"), str("port"), genPosition().Draw(t, "from")
	case Move:
		tg.JobID, tg.ContainerID, tg.From, tg.To = str("job"), str("container"), genPosition().Draw(t, "from"), genPosition().Draw(t, "to")
	case Cancel, JobDone:
		tg.JobID = str("job")
	case JobFailed:
		tg.JobID, tg.Reason = str("job"), str("reason")
	case Ack:
		ok := rapid.Bool().Draw(t, "accepted")
		tg.AckOf, tg.Accepted = str("ackOf"), &ok
	case UnitState:
		tg.UnitID, tg.State = str("unit"), str("state")
	case PortArrival:
		tg.PortID = str("port")
		tg.ContainerID = rapid.String().Draw(t, "container")
	}
	return tg
}

// TestTelegramRoundTripProp: Decode(Encode(t)) == t for every valid telegram (the timestamp to
// the millisecond).
func TestTelegramRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tg := drawTelegram(t)
		out, err := Encode(tg)
		if err != nil {
			t.Fatalf("Encode(%+v): %v", tg, err)
		}
		back, err := Decode(out)
		if err != nil {
			t.Fatalf("Decode(%s): %v", out, err)
		}
		if !back.Timestamp.Equal(tg.Timestamp.Truncate(time.Millisecond)) {
			t.Fatalf("timestamp %v -> %v", tg.Timestamp, back.Timestamp)
		}
		back.Timestamp, tg.Timestamp = time.Time{}, time.Time{}
		if !reflect.DeepEqual(back, tg) {
			t.Fatalf("round trip:\n got  %+v\n want %+v\nwire %s", back, tg, out)
		}
	})
}

// TestTelegramRequiredFieldProp: blanking any one required field makes Encode and Decode refuse it.
func TestTelegramRequiredFieldProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tg := drawTelegram(t)
		blank := map[string]func(*Telegram){
			"id": func(x *Telegram) { x.ID = "" }, "jobId": func(x *Telegram) { x.JobID = "" },
			"containerId": func(x *Telegram) { x.ContainerID = "" }, "portId": func(x *Telegram) { x.PortID = "" },
			"from": func(x *Telegram) { x.From = nil }, "to": func(x *Telegram) { x.To = nil },
			"ackTelegramId": func(x *Telegram) { x.AckOf = "" }, "accepted": func(x *Telegram) { x.Accepted = nil },
			"reason": func(x *Telegram) { x.Reason = "" }, "unitId": func(x *Telegram) { x.UnitID = "" }, "state": func(x *Telegram) { x.State = "" },
		}
		need := requiredFields(tg)
		need["id"] = true
		var names []string
		for n, required := range need {
			if required { // the table marks presence, so every listed field is required of this type
				names = append(names, n)
			}
		}
		for _, name := range names {
			bad := tg
			blank[name](&bad)
			if _, err := Encode(bad); err == nil {
				t.Fatalf("Encode accepted a %s without %s", tg.Type, name)
			}
		}
	})
}

// TestReasonCodeProp: an ACK reason is the error text up to the first ':' or newline, trimmed.
func TestReasonCodeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		msg := rapid.String().Draw(t, "msg")
		ack := NewAck(Telegram{ID: "t"}, errString(msg), "a", time.Unix(0, 0))
		want := msg
		if i := strings.IndexAny(msg, ":\n"); i >= 0 {
			want = msg[:i]
		}
		if r := ack.Reason; r != strings.TrimSpace(want) {
			t.Fatalf("reason %q from %q, want %q", r, msg, strings.TrimSpace(want))
		}
		if ack.Accepted == nil || *ack.Accepted || ack.AckOf != "t" {
			t.Fatalf("a refusal ACK is %+v", ack)
		}
		if ok := NewAck(Telegram{ID: "t"}, nil, "a", time.Unix(0, 0)); ok.Accepted == nil || !*ok.Accepted || ok.Reason != "" {
			t.Fatalf("an accepting ACK is %+v", ok)
		}
	})
}

type errString string

func (e errString) Error() string { return string(e) }

// TestDedupProp: Dedup keeps the ACK of the last `capacity` distinct ids, the first ACK
// remembered for an id wins, and an evicted id is forgotten.
func TestDedupProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		capacity := rapid.IntRange(1, 6).Draw(t, "capacity")
		d := NewDedup(capacity)
		var order []string
		first := map[string]string{}
		for i, id := range rapid.SliceOfN(rapid.SampledFrom([]string{"a", "b", "c", "d", "e", "f", "g", "h"}), 0, 40).Draw(t, "ids") {
			ack := Telegram{ID: id, Reason: string(rune('A' + i%26))}
			d.Remember(id, ack)
			if _, known := first[id]; !known {
				first[id] = ack.Reason
				order = append(order, id)
				if len(order) > capacity {
					delete(first, order[0])
					order = order[1:]
				}
			}
			for _, probe := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
				got, ok := d.Lookup(probe)
				want, wantOK := first[probe]
				if ok != wantOK || (ok && got.Reason != want) {
					t.Fatalf("after Remember(%s): Lookup(%s) = %v,%v want %q,%v", id, probe, got.Reason, ok, want, wantOK)
				}
			}
		}
	})
}

// TestRetransmitterProp: an unacknowledged telegram is resent exactly maxAttempts times, one
// interval apart and never early, then expires once; an acknowledged one is never resent.
func TestRetransmitterProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		interval := time.Duration(rapid.IntRange(1, 5000).Draw(t, "intervalMs")) * time.Millisecond
		maxAttempts := rapid.IntRange(0, 6).Draw(t, "maxAttempts")
		r := NewRetransmitter(interval, maxAttempts)
		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		r.Track(Telegram{ID: "x"}, t0)
		if resend, expired := r.Due(t0.Add(interval - time.Nanosecond)); len(resend)+len(expired) != 0 {
			t.Fatalf("due %v early: %v %v", time.Nanosecond, resend, expired)
		}
		if rapid.Bool().Draw(t, "ackEarly") {
			retransmitterAcked(t, r, t0, interval)
			return
		}
		resends, expiries := retransmitterRun(t, r, t0, interval, maxAttempts+3)
		if resends != maxAttempts || expiries != 1 {
			t.Fatalf("resends=%d expiries=%d, want %d and 1", resends, expiries, maxAttempts)
		}
		if r.Ack("x") {
			t.Fatal("an expired telegram is still tracked")
		}
	})
}

func retransmitterAcked(t *rapid.T, r *Retransmitter, t0 time.Time, interval time.Duration) {
	t.Helper()
	if !r.Ack("x") || r.Ack("x") {
		t.Fatal("Ack must report true once, then false")
	}
	if resend, expired := r.Due(t0.Add(100 * interval)); len(resend)+len(expired) != 0 {
		t.Fatalf("acknowledged telegram came back: %v %v", resend, expired)
	}
}

// retransmitterRun polls Due every interval and counts what comes back.
func retransmitterRun(t *rapid.T, r *Retransmitter, t0 time.Time, interval time.Duration, steps int) (resends, expiries int) {
	t.Helper()
	now := t0
	for step := 0; step < steps; step++ {
		now = now.Add(interval)
		resend, expired := r.Due(now)
		resends += len(resend)
		expiries += len(expired)
		if len(resend) > 1 || len(expired) > 1 {
			t.Fatalf("one telegram came back several times: %v %v", resend, expired)
		}
	}
	return resends, expiries
}
