package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// the live one is not for tests
func init() { checkGuard = func() {} }

const testServer = "5eb9d3dc9f8b00eceeacc1f0a6575a85a30aa822adbf21679189c0f724b9e12f"

type fakeGuard struct {
	guardOps
	mods             string
	calls            []string
	state            *guardState
	sum              string
	start, clock     time.Time
	n                int
	loadErr, sumErr  error
	writeErr, runErr error
	bootID           string
}

func newFakeGuard() *fakeGuard {
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	g := &fakeGuard{sum: testServer, start: t0, clock: t0.Add(5 * time.Second), bootID: "a"}
	g.guardOps = guardOps{
		pactl: func(a ...string) (string, error) {
			switch a[0] {
			case "list":
				return g.mods, nil
			case "load-module":
				g.calls = append(g.calls, strings.Join(a, " "))
				if g.loadErr != nil {
					return "", g.loadErr
				}
				g.mods += "Module #40\n\tName: " + a[1] + "\n\tArgument: " + a[2] + "\n"
			case "unload-module":
				g.calls = append(g.calls, strings.Join(a, " "))
				g.mods = ""
			}
			return "", nil
		},
		server:   func() (string, error) { return g.sum, g.sumErr },
		run:      func() time.Time { return g.start },
		restarts: func() (int, error) { return g.n, g.runErr },
		boot:     func() string { return g.bootID },
		read: func() (guardState, bool) {
			if g.state == nil {
				return guardState{}, false
			}
			return *g.state, true
		},
		write: func(s guardState) error {
			if g.writeErr != nil {
				return g.writeErr
			}
			g.state = &s
			return nil
		},
		now: func() time.Time { return g.clock },
		rev: "aaaa1111",
	}
	return g
}

// again is a new run of the sound service that much after the last loading.
func (g *fakeGuard) again(after time.Duration, bySystemd bool) {
	g.mods = ""
	g.start = g.clock.Add(after)
	g.clock = g.start.Add(5 * time.Second)
	if g.n = 0; bySystemd {
		g.n = g.state.Restarts + 1
	}
}

func (g *fakeGuard) took(t *testing.T, want bool, calls ...string) {
	t.Helper()
	g.calls = nil
	said := keepGuard(g.guardOps, want)
	if strings.Join(g.calls, "|") != strings.Join(calls, "|") {
		t.Fatalf("did %q, want %q (said %q)", g.calls, calls, said)
	}
}

const loadGuard = "load-module module-sfeq-guard rev=aaaa1111"

func TestGuardIsLoadedOncePerRun(t *testing.T) {
	g := newFakeGuard()
	g.took(t, true, loadGuard)
	g.took(t, true)
	g.mods = "" // unloaded by hand
	g.took(t, true)
	g.again(time.Hour, true)
	g.took(t, true, loadGuard)
}

func TestGuardOnlyIntoTheServerItWasMadeFor(t *testing.T) {
	for name, change := range map[string]func(*fakeGuard){
		"another build":      func(g *fakeGuard) { g.sum = strings.Repeat("0", 64) },
		"no checksum":        func(g *fakeGuard) { g.sumErr = errors.New("no") },
		"no module":          func(g *fakeGuard) { g.rev = "" },
		"no start":           func(g *fakeGuard) { g.start = time.Time{} },
		"nothing to note in": func(g *fakeGuard) { g.writeErr = errors.New("full") },
	} {
		t.Run(name, func(t *testing.T) {
			g := newFakeGuard()
			change(g)
			g.took(t, true)
		})
	}
}

func TestGuardAfterAnEndOfTheSoundService(t *testing.T) {
	const soon, late = time.Minute, 11 * time.Minute
	for name, c := range map[string]struct {
		after     time.Duration
		bySystemd bool
		change    func(*fakeGuard)
		load      bool
	}{
		"by itself soon":            {after: soon, bySystemd: true},
		"by itself late":            {after: late, bySystemd: true, load: true},
		"for the user":              {after: soon, load: true},
		"systemd does not say":      {after: soon, change: func(g *fakeGuard) { g.runErr = errors.New("no") }},
		"the phone was started":     {after: soon, bySystemd: true, change: func(g *fakeGuard) { g.bootID = "b" }, load: true},
		"another module since then": {after: soon, bySystemd: true, change: func(g *fakeGuard) { g.state.Rev = "0000" }, load: true},
		"another server since then": {after: soon, bySystemd: true, change: func(g *fakeGuard) { g.state.Server = "0000" }, load: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newFakeGuard()
			g.took(t, true, loadGuard)
			g.again(c.after, c.bySystemd)
			if c.change != nil {
				c.change(g)
			}
			if c.load {
				g.took(t, true, loadGuard)
				return
			}
			g.took(t, true)
			// also after hours
			g.runErr = nil
			g.again(5*time.Hour, false)
			g.took(t, true)
			// there is another one
			g.rev = "bbbb2222"
			g.took(t, true, "load-module module-sfeq-guard rev=bbbb2222")
		})
	}
}

// The sound service may have ended for another reason: given up, it is tried
// again after the next start of the phone, but not for ever.
func TestGuardIsTriedAgainAfterAStartOfThePhone(t *testing.T) {
	g := newFakeGuard()
	bad := func() {
		t.Helper()
		g.took(t, true, loadGuard)
		g.again(time.Minute, true)
		g.took(t, true)
	}
	boot := func(id string, after time.Duration) { g.bootID = id; g.again(after, false) }
	bad()
	boot("b", time.Hour)
	bad()
	boot("c", time.Hour)
	g.took(t, true, loadGuard)
	boot("d", 2*guardFine) // that run was fine
	for _, id := range []string{"e", "f", "g"} {
		bad()
		if now, _ := g.state.givenUp(g.bootID); !now {
			t.Error("not given up")
		}
		boot(id, 2*guardFine)
	}
	g.took(t, true)
	if _, forGood := g.state.givenUp(g.bootID); !forGood {
		t.Error("tried for ever")
	}
}

// systemd counts from 0 again after a restart for the user, so an end of the
// sound service can look like one: only so many of them in a row are believed.
func TestGuardAfterManyRestarts(t *testing.T) {
	g := newFakeGuard()
	g.took(t, true, loadGuard)
	for i := 1; i < guardUnsure; i++ {
		g.again(time.Minute, false)
		g.took(t, true, loadGuard)
	}
	g.again(time.Hour, false) // it held: from the start
	g.took(t, true, loadGuard)
	for i := 1; i < guardUnsure; i++ {
		g.again(time.Minute, false)
		g.took(t, true, loadGuard)
	}
	g.again(time.Minute, false)
	g.took(t, true)
}

// Its work is done when a change of output fails, which can be hours after it
// was loaded.
func TestGuardWithASoundServiceThatEndsAgainAndAgain(t *testing.T) {
	g := newFakeGuard()
	g.took(t, true, loadGuard)
	for i := 1; i < guardEnds; i++ {
		g.again(5*time.Hour, true)
		g.took(t, true, loadGuard)
	}
	g.again(5*time.Hour, false) // a restart for the user: it held
	g.took(t, true, loadGuard)
	for i := 1; i < guardEnds; i++ {
		g.again(5*time.Hour, true)
		g.took(t, true, loadGuard)
	}
	g.again(5*time.Hour, true)
	g.took(t, true)
}

// One that is not confirmed is tried again in the same run, a few times.
func TestGuardIsTriedAgain(t *testing.T) {
	g := newFakeGuard()
	g.loadErr = errors.New("timeout")
	g.took(t, true, loadGuard)
	g.loadErr = nil
	g.took(t, true, loadGuard)
	g.mods = "" // by hand
	g.took(t, true)

	g = newFakeGuard()
	g.loadErr = errors.New("timeout")
	for range guardTries {
		g.took(t, true, loadGuard)
	}
	g.took(t, true)

	// it was loaded, only the answer was late
	g = newFakeGuard()
	g.loadErr = errors.New("timeout")
	g.took(t, true, loadGuard)
	g.loadErr, g.mods = nil, "Module #40\n\tName: module-sfeq-guard\n\tArgument: rev=aaaa1111\n"
	g.took(t, true)
	g.mods = ""
	g.took(t, true)
}

func TestGuardNotIntoAServerThatJustChanged(t *testing.T) {
	g := newFakeGuard()
	n := 0
	g.server = func() (string, error) {
		if n++; n > 1 {
			return "another", nil
		}
		return g.sum, nil
	}
	g.took(t, true)
}

// It is noted before it is loaded: one that ends the sound service while it is
// being loaded is not loaded a second time.
func TestGuardThatEndsTheSoundServiceAtOnce(t *testing.T) {
	g := newFakeGuard()
	g.loadErr = errors.New("connection terminated")
	g.took(t, true, loadGuard)
	g.loadErr = nil
	g.again(time.Second, true)
	g.took(t, true)
}

func TestGuardUpdateAndCompatibilityMode(t *testing.T) {
	g := newFakeGuard()
	g.took(t, true, loadGuard)
	g.rev = "bbbb2222"
	g.took(t, true, "unload-module module-sfeq-guard", "load-module module-sfeq-guard rev=bbbb2222")
	g.took(t, false, "unload-module module-sfeq-guard")
	g.took(t, false)
	g.took(t, true, "load-module module-sfeq-guard rev=bbbb2222") // the mode is off again
	g.rev = ""                                                    // a package without the module
	g.took(t, true, "unload-module module-sfeq-guard")
}

func TestMappedCore(t *testing.T) {
	const l = "7f8a000000-7f8a010000 r-xp 00000000 fd:01 1234                       /usr/lib64/pulseaudio/libpulsecore-17.0.so"
	p, n, err := mappedCore("7f-80 rw-p 0 00:00 0\n" + l + "\n" + strings.Replace(l, "r-xp", "rw-p", 1) + "\n")
	if p != "/usr/lib64/pulseaudio/libpulsecore-17.0.so" || n != 1234 || err != nil {
		t.Fatal(p, n, err)
	}
	for _, bad := range []string{"", l + " (deleted)", l + "\n" + strings.Replace(l, "1234", "1235", 1)} {
		if _, _, err := mappedCore(bad); err == nil {
			t.Errorf("taken: %q", bad)
		}
	}
}

// The checksums here are the ones whose layout is in guard/servers.
func TestGuardServersAreChecked(t *testing.T) {
	files, err := filepath.Glob("../guard/servers/*.txt")
	if err != nil || len(files) != len(guardServers) {
		t.Fatalf("%d texts for %d builds: %v", len(files), len(guardServers), err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`(?m)^libpulsecore: ([0-9a-f]{64}) `).FindSubmatch(b)
		if m == nil || guardServers[string(m[1])]+".txt" != filepath.Base(f) {
			t.Errorf("%s: its checksum is not in guardServers", f)
		}
	}
}

// The module only knows the streams it sees taken off, so it does not come in
// while some are off already: they would be believed safe.
func TestGuardWaitsUntilTheMusicHasAnOutput(t *testing.T) {
	g := newFakeGuard()
	again, off := 0, true
	g.guardOps.again = func() { again++ }
	g.guardOps.ready = func(string) error {
		if off {
			return errNoRouteOutput
		}
		return nil
	}
	if s := keepGuard(g.guardOps, true); len(g.calls) != 0 || again != 1 || g.state != nil {
		t.Fatalf("%q %q, again %d, noted %v", s, g.calls, again, g.state)
	}
	off = false
	if keepGuard(g.guardOps, true); len(g.calls) != 1 || again != 1 {
		t.Errorf("%q, again %d", g.calls, again)
	}
}
