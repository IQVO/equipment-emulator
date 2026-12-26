package mqtt

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/IQVO/equipment-emulator/internal/adapters/telegram"
)

func TestDecodeErrorsNeverQuoteThePayload(t *testing.T) {
	for _, payload := range []string{
		`{"telegramId": 987654321}`,
		`{"telegramId":"a","type":"STORE","timestamp":"987654321"}`,
		`{"telegramId":"a","type":"987654321","timestamp":"2026-01-01T00:00:00Z"}`,
		`{"telegramId": 9x}`,
	} {
		_, err := telegram.Decode([]byte(payload))
		if err == nil {
			t.Fatalf("%s decoded", payload)
		}
		if got := describe(err); strings.Contains(got, "987654321") || strings.Contains(got, "'x'") {
			t.Errorf("describe(%s) = %q", payload, got)
		}
	}
	var n struct{ N int }
	if got := describe(json.Unmarshal([]byte(`{"N":1.5}`), &n)); strings.Contains(got, "1.5") {
		t.Errorf("describe = %q", got)
	}
}

func TestSenderTextIsSingleLineAndBounded(t *testing.T) {
	got := describe(errors.New("a\r\nb" + strings.Repeat("x", 500)))
	if strings.ContainsAny(got, "\r\n") || len(got) > maxText {
		t.Errorf("clean = %q (%d)", got, len(got))
	}
}
