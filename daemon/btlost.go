package main

// Players left without an output when Bluetooth headphones stop working.
// When the headphones lose music mode but stay connected (their A2DP
// profile breaks), the audio policy still sends media to them, and the
// sound service puts the players on the null sink: they play on, silently.
// The policy moves them itself when the headphones really disconnect, so
// after a few seconds the players are paused, as they are when headphones
// are pulled out. One that cannot be paused goes to the phone's output,
// where the policy sends media without headphones.
//
// The policy also uses the null sink on purpose, to mute streams. Those are
// left alone: only while the policy's own target is Bluetooth music and no
// Bluetooth sink exists is a player there by accident.

import (
	"errors"
	"log"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

const (
	lostWait   = 4 * time.Second  // for the policy, then for the pause
	lostWindow = 20 * time.Second // look this long after a change
)

var reRouteTarget = regexp.MustCompile(`(?m)^\s+policy\.sink_route\.target = "([^"]*)"`)

// routeTarget: where the policy sends media, from `pactl list modules`.
func routeTarget(modules string) string {
	if m := reRouteTarget.FindStringSubmatch(modules); m != nil {
		return m[1]
	}
	return ""
}

// stranded returns the players that play into a null sink because the
// Bluetooth output they are meant for does not exist.
func stranded(sinksOut string, ins []input, target string) []string {
	if !strings.HasPrefix(target, "bta2dp") {
		return nil
	}
	null := map[string]bool{}
	for _, blk := range strings.Split(sinksOut, "Sink #") {
		if strings.Contains(blk, "Name: bluez_sink.") {
			return nil
		}
		if strings.Contains(blk, "Driver: module-null-sink") && !strings.Contains(blk, "Name: "+standinSink+"\n") {
			idx, _, _ := strings.Cut(blk, "\n")
			null[strings.TrimSpace(idx)] = true
		}
	}
	var ids []string
	for _, in := range ins {
		if strings.HasSuffix(in.props["policy.group"], "call") {
			return nil
		}
		if null[in.sink] && !in.corked && !isEqStream(in) && eqGroups[in.props["policy.group"]] {
			ids = append(ids, in.id)
		}
	}
	return ids
}

// unknownStream: something plays there, but the streams must not be looked at.
const unknownStream = ""

// playsToNull: a null output that is not ours runs.
func playsToNull(sinksOut string) bool {
	for _, blk := range strings.Split(sinksOut, "Sink #") {
		if strings.Contains(blk, "Driver: module-null-sink") && !strings.Contains(blk, "Name: "+standinSink+"\n") && strings.Contains(blk, "State: RUNNING") {
			return true
		}
	}
	return false
}

// lostOutput remembers the stranded players between looks.
type lostOutput struct {
	since  time.Time // zero: none
	paused time.Time // when they were paused
	moved  map[string]bool
}

// step: pause the players now? which streams to move to the phone's output?
func (l *lostOutput) step(ids []string, now time.Time) (pause bool, move []string) {
	if len(ids) == 0 {
		*l = lostOutput{}
		return false, nil
	}
	switch {
	case l.since.IsZero():
		l.since = now
	case l.paused.IsZero():
		if now.Sub(l.since) >= lostWait {
			l.paused = now
			return true, nil
		}
	case now.Sub(l.paused) >= lostWait:
		for _, id := range ids {
			if !l.moved[id] {
				if l.moved == nil {
					l.moved = map[string]bool{}
				}
				l.moved[id] = true
				move = append(move, id)
			}
		}
	}
	return false, move
}

// ---------- live ----------

var (
	lostNow   lostOutput   // guarded by routeMu
	lostUntil atomic.Int64 // look until then (Unix time)
)

// watchLost: something changed that can strand a player.
func watchLost() { lostUntil.Store(time.Now().Add(lostWindow).Unix()) }

func checkLost() {
	if time.Now().Unix() > lostUntil.Load() {
		return
	}
	routeMu.Lock() // not during a switch
	defer routeMu.Unlock()
	sinksOut, err := looks.list("sinks")
	if err != nil {
		return
	}
	// the modules are only read when a player really sits on a null sink
	insOut, err := looks.list("sink-inputs")
	ins := parseInputs(insOut)
	ids := stranded(sinksOut, ins, "bta2dp")
	if errors.Is(err, errNoRouteOutput) {
		looks.stale("sinks") // for the state
		to := routeTarget(looks.last("modules"))
		if out, err := looks.list("sinks"); err == nil && strings.HasPrefix(to, "bta2dp") && !callRoute(to) && playsToNull(out) {
			ids = []string{unknownStream}
		}
	} else if len(ids) > 0 {
		mods, err := looks.list("modules")
		if err != nil {
			return
		}
		ids = stranded(sinksOut, ins, routeTarget(mods))
	}
	pause, move := lostNow.step(ids, time.Now())
	if len(ids) > 0 && (ids[0] != unknownStream || lostNow.paused.IsZero()) {
		watchLost() // until it is settled
	}
	if pause {
		log.Printf("the Bluetooth output is gone: pausing the music")
		var stopped []string
		for _, p := range mprisPlaying() {
			if err := mprisCall(p, "Pause"); err != nil {
				log.Printf("pause %s: %v", p, err)
			} else {
				stopped = append(stopped, p)
			}
		}
		holdMusic(switchedAway(time.Now()), stopped) // it was our switch: the music goes on after it
	}
	for _, id := range move {
		if id == unknownStream {
			continue
		}
		out := phoneOutput()
		if out == "" {
			return
		}
		log.Printf("the Bluetooth output is gone: moving stream %s to %s", id, out)
		if _, err := pactl("move-sink-input", id, out); err != nil {
			log.Printf("move %s to %s: %v", id, out, err)
		} else {
			displaced[id] = "" // back when there is a Bluetooth output again
		}
	}
}
