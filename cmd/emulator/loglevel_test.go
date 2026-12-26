package main

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
)

func TestLoggerHonoursLogLevel(t *testing.T) {
	for level, want := range map[string]slog.Level{
		"": slog.LevelInfo, "nonsense": slog.LevelInfo, "debug": slog.LevelDebug, "WARN": slog.LevelWarn, "error": slog.LevelError,
	} {
		l := newLogger(&bytes.Buffer{}, level)
		if !l.Enabled(context.Background(), want) || l.Enabled(context.Background(), want-1) {
			t.Errorf("LOG_LEVEL %q: minimum level is not %v", level, want)
		}
	}
}
