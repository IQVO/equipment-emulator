package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

type nopPublisher struct{}

func (nopPublisher) PublishState(context.Context, robot.State, time.Time) error { return nil }
func (nopPublisher) PublishConnection(context.Context, string, string, string, time.Time) error {
	return nil
}
func (nopPublisher) PublishFactsheet(context.Context, robot.Factsheet, time.Time) error {
	return nil
}
func (nopPublisher) PublishEvents(context.Context, string, []asrs.Event, time.Time) error {
	return nil
}

func testEngine(t *testing.T) *engine.Engine {
	t.Helper()
	w := engine.World{Robots: []engine.RobotSpec{{Manufacturer: "EMU", SerialNumber: "R1", MapID: "S1", Speed: 1}}}
	clock, robots, systems, nodes, err := w.Build(time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	e := engine.New(clock, robots, systems, nodes, nopPublisher{}, nopPublisher{})
	e.Configure(w, 1)
	return e
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestNewMCPServerIsOffWithAnEmptyAddress(t *testing.T) {
	if srv := newMCPServer("", testEngine(t), discardLogger(), "equipment-emulator"); srv != nil {
		t.Fatalf("an empty MCP_ADDR must disable the listener, got %+v", srv)
	}
	srv := newMCPServer(":0", testEngine(t), discardLogger(), "equipment-emulator")
	if srv == nil || srv.ReadHeaderTimeout <= 0 {
		t.Fatalf("server = %+v, want one with a read header timeout", srv)
	}
}

// The MCP handler is mounted at /mcp and at the root, next to /healthz, and
// drives the SAME engine the admin API drives.
func TestMCPRouterServesToolsAtBothPathsAndHealth(t *testing.T) {
	eng := testEngine(t)
	srv := httptest.NewServer(newMCPServer(":0", eng, discardLogger(), "equipment-emulator").Handler)
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %v, %v", resp, err)
	}
	_ = resp.Body.Close()

	for _, path := range []string{"/mcp", "/"} {
		client := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "0"}, nil)
		session, err := client.Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: srv.URL + path}, nil)
		if err != nil {
			t.Fatalf("connect %s: %v", path, err)
		}
		res, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "inject_fault", Arguments: map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"}})
		if err != nil || res.IsError {
			t.Fatalf("inject over %s: %v %+v", path, err, res)
		}
		_ = session.Close()
		if got := eng.ActiveFaults(); len(got) != 1 {
			t.Fatalf("%s: the engine did not see the fault: %+v", path, got)
		}
		if _, err := eng.ApplyFault(t.Context(), engine.Fault{Kind: engine.FaultRobotBlocked, Target: "R1"}, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestServeReturnsTheListenErrorOfASecondServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	admin := &http.Server{Addr: "127.0.0.1:0", ReadHeaderTimeout: time.Second}
	second := &http.Server{Addr: l.Addr().String(), ReadHeaderTimeout: time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := serve(ctx, admin, time.Hour, func() {}, second); err == nil {
		t.Fatal("serve must return the second server's listen error")
	}
}

func TestServeStopsEveryServerOnCancel(t *testing.T) {
	admin := &http.Server{Addr: "127.0.0.1:0", ReadHeaderTimeout: time.Second}
	second := &http.Server{Addr: "127.0.0.1:0", ReadHeaderTimeout: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, admin, 5*time.Millisecond, func() {
			select {
			case ticks <- struct{}{}:
			default:
			}
		}, second)
	}()
	<-ticks
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("err = %v", err)
	}
}
