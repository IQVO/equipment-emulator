package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/application/errdesc"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
)

// errorCatalogue names each typed error a tool can meet with the same stable
// slug the admin REST API answers in its problem body's `code`
// (internal/adapters/inbound/http/problems.go), so a client sees one error
// vocabulary over both surfaces. An unknown robot or AS/RS id is a not-found
// answer, never an empty result.
var errorCatalogue = []struct {
	target error
	slug   string
}{
	{engine.ErrUnknownRobot, "robot-not-found"},
	{engine.ErrUnknownAsrs, "asrs-not-found"},
	{engine.ErrUnknownFaultKind, "unknown-fault-kind"},
	{engine.ErrUnknownScenario, slugScenarioNotFound},
	{engine.ErrUnknownRun, slugRunNotFound},
	{engine.ErrScenarioRunning, "scenario-already-running"},
}

// rejectSlugs maps the AS/RS reject reasons a fault can raise to the REST slugs.
var rejectSlugs = map[string]string{
	asrs.ReasonUnknownPort:     "unknown-port",
	asrs.ReasonWrongPortKind:   "wrong-port-kind",
	asrs.ReasonInvalidPosition: "invalid-position",
}

// Errors the adapter raises about the call itself.
const (
	slugBadRequest           = "bad-request"
	slugConfirmationRequired = "confirmation-required"
	slugNotApplied           = "command-not-applied"
	slugInternal             = "internal-error"
	// the scenario tools' own answers (ADR 0008); the admin API has no scenario routes
	slugScenarioNotFound = "scenario-not-found"
	slugRunNotFound      = "scenario-run-not-found"
)

// toolError builds a tool-level error "<slug>: <detail>". Returned from a
// handler it becomes an isError tool result, never a transport failure.
func toolError(slug, detail string) error {
	return fmt.Errorf("%s: %s", slug, detail)
}

// mapError turns a use-case error into the tool error the model sees. Typed
// errors are prefixed with their REST slug and keep their message. Anything
// else is logged and reported generically so infrastructure details (a broker
// URL) never reach the model.
func mapError(ctx context.Context, err error) error {
	for _, entry := range errorCatalogue {
		if errors.Is(err, entry.target) {
			return toolError(entry.slug, logReplacer.Replace(err.Error()))
		}
	}
	var re *asrs.RejectError
	if errors.As(err, &re) {
		if slug, ok := rejectSlugs[re.Reason]; ok {
			return toolError(slug, re.Reason)
		}
	}
	slog.ErrorContext(ctx, "mcp tool failed with an unexpected error", "error", logReplacer.Replace(errdesc.Safe(err)))
	return toolError(slugInternal, "an unexpected internal error occurred")
}

// notApplied is the answer for a change that ran (Applied) but whose publish to
// the broker failed. The detail is logged, not returned: it can name the broker.
func notApplied(ctx context.Context, err error) error {
	slog.ErrorContext(ctx, "mcp change applied but not published", "error", logReplacer.Replace(errdesc.Safe(err)))
	return toolError(slugNotApplied, "the change ran but publishing its effect to the broker failed; repeating it converges")
}
