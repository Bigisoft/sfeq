package main

// Checks that keep the equalizer from getting in the way of the music on
// phones whose audio policy treats its streams differently than on Jolla
// phones.

import (
	"log"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sfeq/internal/eqroute"
)

const eqStreamName = "sfeq-equalizer"

// isEqStream: an equalizer's own output stream (ours or another filter's).
func isEqStream(in input) bool {
	return in.props["media.name"] == eqStreamName || in.props[eqMark] != "" || in.props["media.role"] == "filter" ||
		strings.HasPrefix(in.props["media.name"], "LADSPA")
}

// Compatibility mode: the equalizer's stream did not get the policy group
// it needs, so no stream is routed through the equalizer.
var (
	compat      atomic.Bool
	compatMu    sync.Mutex
	compatGroup string
)

// setCompat switches compatibility mode, logging only the changes, and
// tells whether it was just switched on.
func setCompat(on bool, group string) bool {
	compatMu.Lock()
	compatGroup = group
	compatMu.Unlock()
	was := compat.Swap(on)
	switch {
	case on && !was:
		log.Printf("compatibility mode: the equalizer's stream is in policy group %q, not \"internal\"; streams are left on their output", group)
	case !on && was:
		log.Printf("compatibility mode off: the equalizer's stream is in policy group \"internal\"")
	}
	if on != was {
		checkGuard()
	}
	return on && !was
}

func compatState() (bool, string) {
	compatMu.Lock()
	defer compatMu.Unlock()
	return compat.Load(), compatGroup
}

// ---------- never leave a player stuck ----------

// sinkInfo is one sink of `pactl list sinks`: index, name, the master it
// plays on and the plugin revision (filter sinks only; "" for plugins from
// before revisions), the module that owns it, the plugin's label, and whether
// the policy may start music on it (eqroute.Property).
type sinkInfo struct {
	idx, name, master, module, rev, label string
	route                                 bool
}

const routeLine = eqroute.Property + ` = "true"`

var rePluginLabel = regexp.MustCompile(`^\s+device\.ladspa\.label = "([^"]*)"`)

var rePluginRev = regexp.MustCompile(`^\s+device\.ladspa\.name = ".*, revision ([0-9a-f]+)"`)

var reSinkHead = regexp.MustCompile(`^Sink #(\d+)`)

// parseSinks reads `pactl list sinks` (C locale).
func parseSinks(out string) []sinkInfo {
	var res []sinkInfo
	for _, l := range strings.Split(out, "\n") {
		if m := reSinkHead.FindStringSubmatch(l); m != nil {
			res = append(res, sinkInfo{idx: m[1]})
			continue
		}
		if len(res) == 0 {
			continue
		}
		c := &res[len(res)-1]
		t := strings.TrimSpace(l)
		if n, ok := strings.CutPrefix(t, "Name: "); ok {
			c.name = n
		} else if t == routeLine {
			c.route = true
		} else if m := reModule.FindStringSubmatch(l); m != nil {
			c.module = m[1]
		} else if m := reMaster.FindStringSubmatch(l); m != nil {
			c.master = m[1]
		} else if m := rePluginRev.FindStringSubmatch(l); m != nil {
			c.rev = m[1]
		} else if m := rePluginLabel.FindStringSubmatch(l); m != nil {
			c.label = m[1]
		}
	}
	return res
}

func isEqSinkName(n string) bool { return isMainEq(n) || strings.HasPrefix(n, btPrefix) }

// stalledEqs returns the equalizer sinks whose own stream is corked or
// gone while a stream playing through them is not corked: the music goes
// in but nothing comes out, and the player stalls. An idle equalizer
// corks its stream; that is normal.
func stalledEqs(sk []sinkInfo, ins []input) []string {
	var res []string
	for _, s := range sk {
		if !isEqSinkName(s.name) || s.module == "" {
			continue
		}
		playing, own, ownCorked := false, false, false
		for _, in := range ins {
			switch {
			case in.module == s.module && isEqStream(in):
				own, ownCorked = true, in.corked
			case in.sink == s.idx && !in.corked && !isEqStream(in):
				playing = true
			}
		}
		if playing && (!own || ownCorked) {
			res = append(res, s.name)
		}
	}
	return res
}

// stallWatch acts on a stall only when it is seen on two looks at least
// stallConfirm apart: right after a stream arrives the equalizer's own
// stream needs a moment to start.
type stallWatch struct{ since map[string]time.Time }

const stallConfirm = 2 * time.Second

func (w *stallWatch) see(stalled []string, now time.Time) []string {
	if w.since == nil {
		w.since = map[string]time.Time{}
	}
	now0 := map[string]bool{}
	var res []string
	for _, n := range stalled {
		now0[n] = true
		t, ok := w.since[n]
		if !ok {
			w.since[n] = now
			continue
		}
		if now.Sub(t) >= stallConfirm {
			res = append(res, n)
			delete(w.since, n)
		}
	}
	for n := range w.since {
		if !now0[n] {
			delete(w.since, n)
		}
	}
	return res
}

// routeGate follows whether streams should go through the equalizer: on
// the change to off the streams are moved back to the output (release),
// on the change to on every stream is tried once more (reset).
type routeGate struct{ on bool }

func (g *routeGate) step(active bool) (release, reset bool) {
	was := g.on
	g.on = active
	return was && !active, active && !was
}

var (
	gate     routeGate
	stalls   stallWatch
	pausedEq = map[string]bool{} // equalizers left out after a stall, guarded by routeMu
)

// releaseTargets: equalizer sink index -> an output that exists.
func releaseTargets(sk []sinkInfo, names []string, phone func() string) map[string]string {
	to := map[string]string{}
	for _, s := range sk {
		if !slices.Contains(names, s.name) || s.master == "" {
			continue
		}
		dst := s.master
		if _, ok := findSink(sk, dst); !ok {
			dst = phone()
		}
		if dst != "" {
			to[s.idx] = dst
		}
	}
	return to
}

// releaseFrom moves the streams playing through the given equalizer
// sinks to the output each plays on, or to the phone's when that is gone.
func releaseFrom(sk []sinkInfo, ins []input, names []string) {
	to := releaseTargets(sk, names, phoneOutput)
	for _, in := range ins {
		if dst, ok := to[in.sink]; ok && !isEqStream(in) {
			if _, err := pactl("move-sink-input", in.id, dst); err != nil {
				log.Printf("move %s (%s) back to %s: %v", in.id, in.props["application.name"], dst, err)
			}
		}
	}
}

// watchdog: an equalizer whose own stream stays corked or gone while music
// plays through it gets its streams moved back to its output and is left
// out of routing until the equalizer is turned on again or the sound
// service restarts.
func watchdog() {
	routeMu.Lock()
	defer routeMu.Unlock()
	sk, ins, ok := soundState()
	// music that starts there is there with the equalizer off too
	if !ok || !gate.on && placedOn(sk, ins) == "" {
		return
	}
	bad := stalls.see(stalledEqs(sk, ins), looks.clock())
	if len(bad) == 0 {
		return
	}
	// both looks may have been at the same kept answer: ask before acting
	looks.stale("sink-inputs")
	if sk, ins, ok = soundState(); !ok {
		return
	}
	still := stalledEqs(sk, ins)
	if bad = slices.DeleteFunc(bad, func(n string) bool { return !slices.Contains(still, n) }); len(bad) == 0 {
		return
	}
	for _, n := range bad {
		log.Printf("watchdog: the stream of %s is stopped while music plays through it: moving the music back to the output", n)
		pausedEq[n] = true
		publishPaused()
		go checkOutput()
	}
	releaseFrom(sk, ins, bad)
}
