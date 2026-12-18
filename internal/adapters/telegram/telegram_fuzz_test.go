package telegram

import (
	"strings"
	"testing"
	"time"
)

// requiredFields is the protocol's table of what each type must carry (docs/telegram-protocol.md),
// written out independently of validate.
func requiredFields(tg Telegram) map[string]bool {
	switch tg.Type {
	case Store:
		return map[string]bool{"jobId": tg.JobID != "", "containerId": tg.ContainerID != "", "portId": tg.PortID != "", "to": tg.To != nil}
	case Retrieve:
		return map[string]bool{"jobId": tg.JobID != "", "containerId": tg.ContainerID != "", "portId": tg.PortID != "", "from": tg.From != nil}
	case Move:
		return map[string]bool{"jobId": tg.JobID != "", "containerId": tg.ContainerID != "", "from": tg.From != nil, "to": tg.To != nil}
	case Cancel, JobDone:
		return map[string]bool{"jobId": tg.JobID != ""}
	case JobFailed:
		return map[string]bool{"jobId": tg.JobID != "", "reason": tg.Reason != ""}
	case Ack:
		return map[string]bool{"ackTelegramId": tg.AckOf != "", "accepted": tg.Accepted != nil}
	case UnitState:
		return map[string]bool{"unitId": tg.UnitID != "", "state": tg.State != ""}
	case PortArrival:
		return map[string]bool{"portId": tg.PortID != ""}
	case StateRequest:
		return map[string]bool{}
	}
	return nil // unknown type
}

// FuzzTelegramDecode: for any bytes Decode never panics. A decoded telegram has an id, a known
// type and every field its type requires, and survives Encode -> Decode (the timestamp to the
// millisecond). A refusal is a MALFORMED error whose ACK reason is the bare code MALFORMED.
func FuzzTelegramDecode(f *testing.F) {
	f.Add([]byte(`{"telegramId":"t1","type":"STORE","timestamp":"2026-11-19T08:00:00.000Z","jobId":"j1","containerId":"C1","portId":"IN1","to":{"aisle":1,"level":2,"slot":10,"depth":1}}`))
	f.Add([]byte(`{"telegramId":"t2","type":"ACK","timestamp":"2026-11-19T08:00:00Z","ackTelegramId":"t1","accepted":false,"reason":"X"}`))
	f.Add([]byte(`{"telegramId":"t3","type":"STATE_REQUEST","timestamp":"2026-11-19T08:00:00.123456789+02:00"}`))
	f.Add([]byte(`{`))
	f.Add([]byte(``))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		tg, err := Decode(data)
		if err != nil {
			checkRefusal(t, tg, err)
			return
		}
		checkAccepted(t, data, tg)
	})
}

func checkRefusal(t *testing.T, tg Telegram, err error) {
	t.Helper()
	if !strings.HasPrefix(err.Error(), "MALFORMED: ") {
		t.Fatalf("Decode error %q is not MALFORMED", err)
	}
	if r := NewAck(tg, err, "a1", time.Unix(0, 0)).Reason; r != "MALFORMED" {
		t.Fatalf("ACK reason %q for %q, want the bare code MALFORMED", r, err)
	}
}

func checkAccepted(t *testing.T, data []byte, tg Telegram) {
	t.Helper()
	if tg.ID == "" {
		t.Fatalf("Decode(%q) accepted a telegram without id", data)
	}
	need := requiredFields(tg)
	if need == nil {
		t.Fatalf("Decode(%q) accepted unknown type %q", data, tg.Type)
	}
	for field, present := range need {
		if !present {
			t.Fatalf("Decode(%q) accepted a %s without %s", data, tg.Type, field)
		}
	}
	if y := tg.Timestamp.UTC().Year(); y > 9999 || y < 0 {
		return // Encode writes the UTC instant; a year outside 0000-9999 has no RFC 3339 form
	}
	out, err := Encode(tg)
	if err != nil {
		t.Fatalf("Encode of a decoded telegram: %v", err)
	}
	back, err := Decode(out)
	if err != nil {
		t.Fatalf("Decode(Encode(%+v)) = %v; wire %s", tg, err, out)
	}
	if want := tg.Timestamp.UTC().Truncate(time.Millisecond); !back.Timestamp.Equal(want) {
		t.Fatalf("timestamp %v -> %v, want %v", tg.Timestamp, back.Timestamp, want)
	}
}
