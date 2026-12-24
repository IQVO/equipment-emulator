package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var adminRoutes = []string{"/faults", "/asrs/ASRS1/seeds", "/asrs/ASRS1/ports/OUT1/container", "/asrs/NOPE/seeds"}

// checkAnswer is the contract of every admin answer: 2xx carry no problem, every refusal is
// application/problem+json with a stable code and a status that matches the HTTP status, and
// nothing is a 5xx (the Recoverer turns a handler panic into a 500).
func checkAnswer(t *testing.T, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	switch {
	case rec.Code >= 500:
		t.Fatalf("%s: status %d (%s)", what, rec.Code, rec.Body.String())
	case rec.Code >= 400:
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("%s: %d with content type %q", what, rec.Code, ct)
		}
		var p problemBody
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code == "" || p.Status != rec.Code {
			t.Fatalf("%s: problem body %q (%v) does not match status %d", what, rec.Body.String(), err, rec.Code)
		}
	case rec.Code == http.StatusNoContent && rec.Body.Len() != 0:
		t.Fatalf("%s: a 204 with a body %q", what, rec.Body.String())
	}
}

func post(h http.Handler, path, body, key string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set(IdempotencyKeyHeader, key)
	}
	h.ServeHTTP(rec, req)
	return rec
}

// FuzzAdminBody: any body on any command endpoint is answered with a 2xx or a problem document,
// never a 5xx, with or without an Idempotency-Key; with a valid key the same request is answered
// the same way twice (replayed, or run again when the refusal is retryable).
func FuzzAdminBody(f *testing.F) {
	f.Add(uint8(0), `{"kind":"ROBOT_BLOCKED","target":"R1","active":true}`, "k1")
	f.Add(uint8(1), `{"position":{"aisle":1,"level":1,"slot":1,"depth":1},"containerId":"C1"}`, "")
	f.Add(uint8(2), `{"containerId":"C1"}`, "k2")
	f.Add(uint8(0), `{}}`, "k3")
	f.Add(uint8(0), `null`, "bad key ")
	f.Add(uint8(3), ``, "")
	f.Fuzz(func(t *testing.T, route uint8, body, key string) {
		h := NewRouter(&fakeAdmin{}, func() bool { return true }, quietLogger(), "equipment-emulator")
		path := adminRoutes[int(route)%len(adminRoutes)]
		first := post(h, path, body, key)
		checkAnswer(t, first, "POST "+path)
		if key == "" || !validKey(key) || first.Code >= 500 {
			return
		}
		second := post(h, path, body, key)
		checkAnswer(t, second, "POST "+path+" again")
		if second.Code != first.Code || second.Body.String() != first.Body.String() {
			t.Fatalf("POST %s with key %q: %d %q, then %d %q", path, key, first.Code, first.Body.String(), second.Code, second.Body.String())
		}
	})
}

var keyPattern = regexp.MustCompile(`^[!-~]([ -~]*[!-~])?$`)

// FuzzValidKey: validKey is exactly the documented pattern ^[!-~]([ -~]*[!-~])?$ with 1 to 128 bytes.
func FuzzValidKey(f *testing.F) {
	for _, s := range []string{"", " ", "a", "a b", " a", "a ", "a\tb", "é", strings.Repeat("k", 128), strings.Repeat("k", 129), "!~"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, k string) {
		if got, want := validKey(k), len(k) >= 1 && len(k) <= 128 && keyPattern.MatchString(k); got != want {
			t.Fatalf("validKey(%q) = %v, want %v", k, got, want)
		}
	})
}
