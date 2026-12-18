package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// robotsAdmin serves a drawn set of robots; the rest is the router tests' fake.
type robotsAdmin struct {
	fakeAdmin
	serials []string
}

func (a *robotsAdmin) Robots() []robot.State {
	out := make([]robot.State, 0, len(a.serials))
	for _, s := range a.serials {
		out = append(out, robot.State{SerialNumber: s})
	}
	return out
}

type robotsPage struct {
	Items      []robotJSON `json:"items"`
	NextCursor string      `json:"nextCursor"`
}

func getRobotsPage(t *rapid.T, h http.Handler, limit int, cursor string) robotsPage {
	q := url.Values{"limit": {fmt.Sprint(limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/robots?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /robots?%s: %d %s", q.Encode(), rec.Code, rec.Body.String())
	}
	var p robotsPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Items) > limit || (p.NextCursor != "" && len(p.Items) != limit) {
		t.Fatalf("page of %d items (limit %d, next %q)", len(p.Items), limit, p.NextCursor)
	}
	return p
}

// TestRobotsPaginationProp: paging GET /robots with any limit visits every robot exactly once, in
// serial order, every page but the last is full, and the last page has no cursor.
func TestRobotsPaginationProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		serials := rapid.SliceOfNDistinct(rapid.StringMatching(`[A-Za-z0-9-]{1,6}`), 0, 40, func(s string) string { return s }).Draw(t, "serials")
		limit := rapid.IntRange(1, 12).Draw(t, "limit")
		h := NewRouter(&robotsAdmin{serials: serials}, func() bool { return true }, quietLogger(), "equipment-emulator")
		var got []string
		cursor := ""
		for pages := 0; pages <= len(serials)+1; pages++ {
			p := getRobotsPage(t, h, limit, cursor)
			for _, r := range p.Items {
				got = append(got, r.SerialNumber)
			}
			if cursor = p.NextCursor; cursor == "" {
				break
			}
		}
		if cursor != "" {
			t.Fatalf("paging does not terminate over %d robots", len(serials))
		}
		if want := slices.Sorted(slices.Values(serials)); !slices.Equal(got, want) {
			t.Fatalf("pages concatenate to %v, want %v", got, want)
		}
	})
}

// TestIdempotencyReplayProp: the same key with the same request runs the command once and replays
// the answer; the same key with another body is refused as reused and runs nothing.
func TestIdempotencyReplayProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := &fakeAdmin{}
		h := NewRouter(a, func() bool { return true }, quietLogger(), "equipment-emulator")
		key := rapid.StringMatching(`[!-~]{1,40}`).Draw(t, "key")
		target := rapid.StringMatching(`R[0-9]`).Draw(t, "target")
		body := fmt.Sprintf(`{"kind":"ROBOT_BLOCKED","target":%q,"active":true}`, target)
		first := post(h, "/faults", body, key)
		if first.Code != http.StatusNoContent {
			t.Fatalf("first answer %d %s", first.Code, first.Body.String())
		}
		for i := 0; i < rapid.IntRange(1, 4).Draw(t, "repeats"); i++ {
			again := post(h, "/faults", body, key)
			if again.Code != first.Code || again.Header().Get(IdempotencyReplayedHeader) != "true" {
				t.Fatalf("repeat %d: %d replayed=%q", i, again.Code, again.Header().Get(IdempotencyReplayedHeader))
			}
		}
		if len(a.faults) != 1 {
			t.Fatalf("the command ran %d times under one key", len(a.faults))
		}
		other := post(h, "/faults", body+" ", key)
		if other.Code != http.StatusConflict || len(a.faults) != 1 {
			t.Fatalf("same key, other body: %d, command ran %d times", other.Code, len(a.faults))
		}
	})
}
