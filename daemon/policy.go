package main

// Checks that keep the equalizer from getting in the way of the music on
// phones whose audio policy treats its streams differently than on Jolla
// phones.

import (
	"log"
	"strings"
	"sync"
	"sync/atomic"
)

const eqStreamName = "sfeq-equalizer"

// isEqStream: an equalizer's own output stream (ours or another filter's).
func isEqStream(in input) bool {
	return in.props["media.name"] == eqStreamName || in.props["media.role"] == "filter" ||
		strings.HasPrefix(in.props["media.name"], "LADSPA")
}

// eqPolicyProblem reports the policy group of an equalizer stream that is
// not in the group "internal" (the policy rule in xpolicy.conf.d/sfeq.conf
// was not applied to it), "none" when it has no group at all. Without that
// group the policy corks or detaches the equalizer's stream on route
// changes, and the music playing through it stalls. No equalizer stream:
// nothing is known yet, no problem.
func eqPolicyProblem(ins []input) (string, bool) {
	for _, in := range ins {
		if in.props["media.name"] != eqStreamName {
			continue
		}
		g := in.props["policy.group"]
		if g == "internal" {
			continue
		}
		if g == "" {
			g = "none"
		}
		return g, true
	}
	return "", false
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
	return on && !was
}

func compatState() (bool, string) {
	compatMu.Lock()
	defer compatMu.Unlock()
	return compat.Load(), compatGroup
}
