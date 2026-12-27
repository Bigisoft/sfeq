package main

// What a restart of the sound would still change, for the note in the app.
//
// Three files of ours are read by the sound service only when it starts: the
// policy rule for the equalizer's own stream, the start file with our outputs,
// and the rule for where music starts (placed.go). Only one that is newer than
// the running sound service waits for a restart. One that was there at its
// start has been read: if the equalizer is still not right then, another
// restart changes nothing, so the user is not asked again.
//
// After a fresh install it takes two starts: the rule for where music starts is
// only written when the running sound service has shown that the start file
// works on this phone.

import (
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// waiting is what the answer goes by; a time is zero without the file.
type waiting struct {
	start                         time.Time // of the sound service
	policy, startFile, rule       time.Time // when they came to be in place
	active                        bool      // the equalizer is loaded
	needsRestart                  bool      // it cannot be, before the policy rule is read
	unsupported, compat, ruleUsed bool
	ruleKnown                     bool      // whether it is used
	now                           time.Time // a file from later than that says nothing
	ruleLater                     bool      // the rule will be written after the next start
}

// steps is how many restarts of the sound are left for the equalizer itself
// and for where music starts, 0: none would help. What else waits for one
// (calls, a plugin from before an update) the app says on its own pages.
func (w waiting) steps() int {
	if w.start.IsZero() || w.unsupported || w.compat {
		return 0
	}
	isNew := func(t time.Time) bool { return t.After(w.start) && !t.After(w.now) }
	later := w.ruleLater && w.rule.IsZero() && isNew(w.startFile)
	switch {
	case !w.active && w.needsRestart && !isNew(w.policy), !w.active && !w.needsRestart && !isNew(w.startFile):
		return 0
	case w.active && w.ruleUsed:
		return 0
	case later:
		return 2
	case !w.active, isNew(w.rule) && w.ruleKnown:
		return 1
	}
	return 0
}

// ruleLater: only the first start with our start file is missing for the rule
// for where music starts (askRoute).
var ruleLater atomic.Bool

var ruleSeen struct {
	sync.Mutex
	start time.Time
	used  bool
	known bool
}

// ruleUsed: the sound service that started then uses the rule, and whether that
// is known. From memory only.
func ruleUsed(start time.Time) (used, known bool) {
	ruleSeen.Lock()
	defer ruleSeen.Unlock()
	if !ruleSeen.start.Equal(start) {
		ruleSeen.start, ruleSeen.used, ruleSeen.known = start, false, false
	}
	if limited.Load() {
		return placedUnseen(), true
	}
	if sinks, inputs, ok := looks.kept(); ok {
		ruleSeen.used, ruleSeen.known = routeInUse(parseSinks(sinks), parseInputs(inputs)), true
	}
	return ruleSeen.used, ruleSeen.known
}

func soundSteps(active bool) int {
	at := func(path string) time.Time {
		fi, err := os.Stat(path)
		if err != nil {
			return time.Time{}
		}
		return changedAt(fi)
	}
	start := soundServiceStart()
	used, known := ruleUsed(start)
	return waiting{start: start, now: time.Now(), policy: at(policyFile), startFile: at(paFile), rule: at(routePaths.File),
		active: active, needsRestart: needsRestart.Load(), unsupported: unsupported.Load(), compat: compat.Load(),
		ruleUsed: used, ruleKnown: known, ruleLater: ruleLater.Load()}.steps()
}
