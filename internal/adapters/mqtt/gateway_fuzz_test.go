package mqtt

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/IQVO/equipment-emulator/internal/adapters/telegram"
	"github.com/IQVO/equipment-emulator/internal/adapters/vda5050"
	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// wireCheck is the engine's publisher for the fuzz targets: it maps every published robot state
// to its VDA 5050 message and marshals it, as the real gateway does, and remembers the first
// failure (a state that cannot be sent is a bug in the model or the mapping).
type wireCheck struct{ bad error }

func (w *wireCheck) PublishState(_ context.Context, s robot.State, at time.Time) error {
	if _, err := json.Marshal(vda5050.FromState(s, vda5050.NewHeader(0, at, s.Manufacturer, s.SerialNumber))); err != nil && w.bad == nil {
		w.bad = err
	}
	return nil
}

func (w *wireCheck) PublishConnection(context.Context, string, string, string, time.Time) error {
	return nil
}

func (w *wireCheck) PublishFactsheet(_ context.Context, f robot.Factsheet, at time.Time) error {
	if _, err := json.Marshal(vda5050.FromFactsheet(f, vda5050.NewHeader(0, at, f.Manufacturer, f.SerialNumber))); err != nil && w.bad == nil {
		w.bad = err
	}
	return nil
}

func (w *wireCheck) PublishEvents(context.Context, string, []asrs.Event, time.Time) error { return nil }

func fuzzEngine(t *testing.T) (*engine.Engine, *wireCheck) {
	t.Helper()
	w := engine.World{
		Robots: []engine.RobotSpec{{Manufacturer: "EMU", SerialNumber: "R1", MapID: "S1", Speed: 1, DrainPerMeter: 1, ChargePerSecond: 1, ActionSeconds: 1}},
		Asrs: []engine.AsrsSpec{{ID: "A1", Aisles: 2, Levels: 2, Slots: 5, BaseSeconds: 1, Ports: []engine.PortSpec{
			{ID: "IN1", Aisle: 1, Kind: "INPUT", NodeID: "in-node"}, {ID: "OUT1", Aisle: 1, Kind: "OUTPUT", NodeID: "out-node"}}}},
	}
	clock, robots, systems, nodes, err := w.Build(simStart)
	if err != nil {
		t.Fatal(err)
	}
	wc := &wireCheck{}
	return engine.New(clock, robots, systems, nodes, wc, wc), wc
}

// FuzzRobotGatewayRawMessage: any payload on a robot's order or instantActions topic never
// panics, whatever the robot does with it; every state the robot publishes afterwards (it is
// stepped on) maps to a message that marshals to JSON.
func FuzzRobotGatewayRawMessage(f *testing.F) {
	f.Add([]byte(orderJSON("o1", 0)), true)
	f.Add([]byte(cancelOrderJSON), false)
	f.Add([]byte(`{"orderId":"o","nodes":[{"nodeId":"a","released":true,"nodePosition":{"x":0,"y":0}},{"nodeId":"b","released":true,"nodePosition":{"x":1e308,"y":-1e308}}],"edges":[{"edgeId":"e","startNodeId":"a","endNodeId":"b","released":true,"maxSpeed":1e308}]}`), true)
	f.Add([]byte(`{"orderId":"o","nodes":[{"nodeId":"a","released":true,"nodePosition":{"x":0,"y":0},"actions":[{"actionId":"x","actionType":"pick","actionParameters":[{"key":"loadId","value":{"a":[1]}}]}]}],"edges":[]}`), true)
	f.Add([]byte(``), false)
	f.Add([]byte(`null`), true)
	f.Fuzz(func(t *testing.T, payload []byte, order bool) {
		eng, wc := fuzzEngine(t)
		g := &RobotGateway{links: map[string]*robotLink{}, cmds: eng, now: eng.Now, log: quietLog()}
		l := newRobotLink(RobotIdentity{Manufacturer: "EMU", SerialNumber: "R1"}, quietLog())
		topic := vda5050.Topic("EMU", "R1", "instantActions")
		if order {
			topic = vda5050.Topic("EMU", "R1", "order")
		}
		ctx := context.Background()
		g.dispatch(ctx, l, inbound{topic: topic, payload: payload})
		for i := 0; i < 4; i++ {
			_ = eng.Step(ctx, 3*time.Second)
		}
		if wc.bad != nil {
			t.Fatalf("a published robot state cannot be marshalled to VDA 5050 JSON: %v (payload %q)", wc.bad, payload)
		}
	})
}

// FuzzAsrsGatewayRawMessage: any payload on the down topic never panics and every telegram the
// gateway answers with is a valid telegram; handling the same bytes twice (a retransmission)
// gets the very same answer back (the dedup cache), and an ACK from the WCS is never answered.
func FuzzAsrsGatewayRawMessage(f *testing.F) {
	for _, s := range []string{storeJSON, cancelJSON, ackOf("x"), `{"telegramId":"m1","type":"BOGUS","timestamp":"2026-11-19T08:00:00.000Z"}`,
		`{"telegramId":"q","type":"STATE_REQUEST","timestamp":"2026-11-19T08:00:00Z"}`, `{"telegramId":"z","type":"JOB_DONE"}`, `{`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, payload []byte) {
		eng, _ := fuzzEngine(t)
		out := &sink{}
		g := newAsrsGateway("A1", eng, eng.Now, quietLog())
		g.pub = out.pub
		ctx := context.Background()
		first, after := g.process(ctx, payload)
		if after != nil {
			after()
		}
		second, _ := g.process(ctx, payload)
		if first != nil {
			g.send(ctx, *first, false, false)
			if _, err := telegram.Encode(*first); err != nil {
				t.Fatalf("the answer to %q is not a valid telegram: %v (%+v)", payload, err, *first)
			}
			if first.Type != telegram.Ack {
				t.Fatalf("answered %q with a %s, want an ACK", payload, first.Type)
			}
		}
		if (first == nil) != (second == nil) || (first != nil && !reflect.DeepEqual(*first, *second)) {
			t.Fatalf("a retransmission of %q was answered differently: %+v then %+v", payload, first, second)
		}
		if tg, err := telegram.Decode(payload); err == nil && tg.Type == telegram.Ack && first != nil {
			t.Fatalf("an ACK was answered with %+v", *first)
		}
	})
}
