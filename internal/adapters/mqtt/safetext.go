package mqtt

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
)

// maxText bounds a sender-chosen value on a log line or a span.
const maxText = 200

// clean makes a sender-chosen value safe to log or to put on a span: control
// characters become spaces and the value is bounded (ADR 0010).
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > maxText {
		s = strings.ToValidUTF8(s[:maxText], "")
	}
	return s
}

// describe turns an error into text that never quotes the payload: decode
// errors carry the offending value, so they are reduced to their class.
func describe(err error) string {
	var syntax *json.SyntaxError
	var mistyped *json.UnmarshalTypeError
	var badTime *time.ParseError
	switch {
	case errors.As(err, &syntax):
		return "MALFORMED: invalid JSON"
	case errors.As(err, &mistyped):
		return "MALFORMED: wrong JSON type for field " + clean(mistyped.Field)
	case errors.As(err, &badTime):
		return "MALFORMED: invalid timestamp"
	case strings.HasPrefix(err.Error(), "MALFORMED: unknown type"):
		return "MALFORMED: unknown type"
	default:
		return clean(err.Error())
	}
}
