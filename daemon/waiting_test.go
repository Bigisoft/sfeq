package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"sfeq/internal/eqroute"
)

func TestSoundSteps(t *testing.T) {
	start := time.Unix(1000, 0)
	old, late := start.Add(-time.Minute), start.Add(time.Minute)
	now := start.Add(time.Hour)
	// a phone where all is in use
	good := waiting{start: start, now: now, ruleKnown: true, policy: old, startFile: old, rule: old, active: true, ruleUsed: true}
	for name, c := range map[string]struct {
		change func(*waiting)
		want   int
	}{
		"all in use": {func(w *waiting) {}, 0},
		"fresh install, the equalizer is loaded": {func(w *waiting) {
			*w = waiting{start: start, now: now, ruleKnown: true, policy: late, startFile: late, active: true, ruleLater: true}
		}, 2},
		"fresh install, no rule for this phone": {func(w *waiting) {
			*w = waiting{start: start, now: now, ruleKnown: true, policy: late, startFile: late, active: true}
		}, 0},
		"its first restart: the rule is written": {func(w *waiting) { w.rule, w.ruleUsed = late, false }, 1},
		"its second restart":                     {func(w *waiting) {}, 0},
		"the start file did not work": {func(w *waiting) {
			w.rule, w.ruleUsed, w.ruleLater = time.Time{}, false, true
		}, 0},
		"update from a version without the rule": {func(w *waiting) {
			w.policy, w.startFile, w.rule, w.ruleUsed = late, late, late, false
		}, 1},
		"update from a version with it":      {func(w *waiting) { w.policy, w.startFile = late, late }, 0},
		"the rule was read, but is not used": {func(w *waiting) { w.ruleUsed = false }, 0},
		"the policy rule is not read yet": {func(w *waiting) {
			w.active, w.needsRestart, w.policy, w.rule, w.ruleUsed = false, true, late, time.Time{}, false
		}, 1},
		"the same, and the rule comes later": {func(w *waiting) {
			*w = waiting{start: start, now: now, ruleKnown: true, policy: late, startFile: late, needsRestart: true, ruleLater: true}
		}, 2},
		"the policy rule was read and is no help": {func(w *waiting) { w.active, w.needsRestart, w.ruleUsed = false, true, false }, 0},
		"not loaded, start file not read yet":     {func(w *waiting) { w.active, w.startFile, w.ruleUsed = false, late, false }, 1},
		"not loaded, start file was read":         {func(w *waiting) { w.active, w.ruleUsed = false, false }, 0},
		"the service has not looked yet":          {func(w *waiting) { w.rule, w.ruleUsed, w.ruleKnown = late, false, false }, 0},
		"installed with a clock that was ahead": {func(w *waiting) {
			w.rule, w.ruleUsed = now.Add(time.Hour), false
		}, 0},
		"the same, and it cannot be loaded": {func(w *waiting) {
			w.active, w.needsRestart, w.policy, w.ruleUsed = false, true, now.Add(time.Hour), false
		}, 0},
		"compatibility mode":     {func(w *waiting) { w.rule, w.ruleUsed, w.compat = late, false, true }, 0},
		"not supported":          {func(w *waiting) { w.active, w.startFile, w.unsupported = false, late, true }, 0},
		"the start is not known": {func(w *waiting) { w.start, w.rule, w.ruleUsed = time.Time{}, late, false }, 0},
	} {
		w := good
		c.change(&w)
		if got := w.steps(); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// While the lists are asked for again it stays as it was, but not for another
// sound service.
func TestRuleUsedIsRemembered(t *testing.T) {
	atStart(true).use(t)
	looks.event("Event 'new' on client #1") // the events come in
	for _, k := range []string{"sinks", "sink-inputs"} {
		if _, err := looks.list(k); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Unix(1000, 0)
	if used, known := ruleUsed(start); !used || !known {
		t.Fatal("it is in use")
	}
	looks.reset(time.Now)
	if used, known := ruleUsed(start); !used || !known {
		t.Error("forgotten")
	}
	if used, known := ruleUsed(start.Add(time.Second)); used || known {
		t.Error("another sound service: not known")
	}
}

func TestAskRouteTellsWhatComesLater(t *testing.T) {
	d := t.TempDir()
	oldPaths, oldBad, oldOn, oldWant, oldArgs := routePaths, routeBad, helperOn, routeWant, startArgs
	defer func() {
		routePaths, routeBad, helperOn, routeWant, startArgs = oldPaths, oldBad, oldOn, oldWant, oldArgs
		ruleLater.Store(false)
		routeAgain.Store(false)
	}()
	routePaths = eqroute.Paths{File: filepath.Join(d, "route.conf")}
	on := true
	routeBad, helperOn = filepath.Join(d, "failed"), func() bool { return on }
	rule := "rule"
	routeWant = func() (string, eqroute.Match, error) {
		return rule, eqroute.Match{Prop: "droid.output.media", Method: "equals", Arg: "true"}, nil
	}
	startArgs = func() []string { return []string{"module-ladspa-sink", "sink_master=sink.out"} }
	p := atStart(false)
	p.modules = moduleText(4, "module-policy-enforcement") // our outputs came after it
	p.use(t)
	look := func(why string, want bool) {
		t.Helper()
		looks.reset(time.Now)
		askRoute()
		if ruleLater.Load() != want {
			t.Errorf("%s: %v", why, !want)
		}
	}
	look("loaded into the running sound service", true)
	sinks := p.sinks
	p.sinks = sinkText(1, "sink.out", "2", sinkOut)
	look("not loaded at all yet", true)
	p.sinks = sinks
	rule = ""
	look("no rule for this phone", false)
	rule = "rule"
	on = false
	look("nobody to write it", false)
	on = true
	if err := os.WriteFile(routeBad, []byte(ruleSum("rule")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	look("it failed before", false)
	// no answer: the regular look tries again
	routeAgain.Store(false)
	no := func(...string) (string, error) { return "", errNoRouteOutput }
	fakePactl.Store(&no)
	looks.reset(time.Now)
	if askRoute(); !routeAgain.Load() {
		t.Error("not tried again")
	}
}
