package main

import (
	"os"
	"strings"
	"testing"
)

// The guard is what makes a question about the streams safe, so it comes before
// everything in watch that may ask one; and the equalizer standing aside
// (compatibility mode) does not make those questions safer.
func TestTheGuardComesFirst(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(string(b), "\nfunc watch() {")
	body, _, _ = strings.Cut(body, "\n}\n")
	at := strings.Index(body, "checkGuard()")
	for _, f := range []string{"resetRouting()", "ensureSink()", "mendRoute()", "followSound()", "clearStandin(", "checkOutput()", "checkCallMusic()", "route()"} {
		if i := strings.Index(body, f); at < 0 || i < at {
			t.Errorf("%s comes before the guard", f)
		}
	}
	defer func(old func()) { checkGuard = old; setCompat(false, "") }(checkGuard)
	checkGuard = func() { t.Error("the guard changes with the compatibility mode") }
	setCompat(true, "x")
	setCompat(false, "")
}
