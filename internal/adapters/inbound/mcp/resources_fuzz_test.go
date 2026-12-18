package mcp

import (
	"strings"
	"testing"
)

// FuzzParseRobotURI: a model-supplied resource URI either yields exactly the one non-empty
// serialNumber that follows the scheme (and the URI is scheme + serial), or an error that
// carries no CR or LF (the error is logged: no forged log lines, CWE-117).
func FuzzParseRobotURI(f *testing.F) {
	for _, s := range []string{robotURIScheme + "R1", robotURIScheme, robotURIScheme + "a/b", "warehouse://other/robots/R1", "", robotURIScheme + "R1\r\nlevel=INFO", "x\ny"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, uri string) {
		serial, err := parseRobotURI(uri)
		if err != nil {
			if strings.ContainsAny(err.Error(), "\r\n") {
				t.Fatalf("parseRobotURI(%q) error %q can forge a log line", uri, err)
			}
			if serial != "" {
				t.Fatalf("parseRobotURI(%q) = %q with an error", uri, serial)
			}
			return
		}
		if serial == "" || strings.Contains(serial, "/") || uri != robotURIScheme+serial {
			t.Fatalf("parseRobotURI(%q) = %q", uri, serial)
		}
	})
}
