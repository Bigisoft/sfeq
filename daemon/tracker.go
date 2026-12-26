package main

import "time"

// moveTracker remembers, per stream, where it was last seen or put, so
// that routing never fights the audio policy:
//   - a new stream on an output is moved to that output's equalizer once;
//   - it is not moved again while it stays where it is (also when the move
//     failed), so change events and the periodic sweep do nothing;
//   - when the policy puts it on another output (headphones connected or
//     gone), it is moved again: that is a route change, not a fight;
//   - when the policy puts it back on the very output it was moved off
//     more than maxBacks times within backWindow, it is left there for
//     good (until the equalizer is turned on again or the stream ends).
//
// Not safe for concurrent use: route() holds routeMu.
type moveTracker struct{ m map[string]*streamMem }

type streamMem struct {
	last   string      // sink it was last seen on or moved to
	from   string      // output it was last moved off
	backs  []time.Time // times it was found back on that output
	gaveUp bool
}

const (
	maxBacks   = 2
	backWindow = 60 * time.Second
)

var tracker = newMoveTracker()

func newMoveTracker() *moveTracker { return &moveTracker{m: map[string]*streamMem{}} }

// shouldMove: the stream is on output sink, which has an equalizer.
func (t *moveTracker) shouldMove(id, sink string, now time.Time) (move, gaveUp bool) {
	s := t.m[id]
	if s == nil {
		t.m[id] = &streamMem{last: sink}
		return true, false
	}
	if s.gaveUp || s.last == sink {
		return false, false
	}
	if sink == s.from {
		keep := s.backs[:0]
		for _, b := range s.backs {
			if now.Sub(b) <= backWindow {
				keep = append(keep, b)
			}
		}
		s.backs = append(keep, now)
		if len(s.backs) > maxBacks {
			s.gaveUp = true
			s.last = sink
			return false, true
		}
	}
	s.last = sink
	return true, false
}

// moved: the stream was moved off output from to sink to.
func (t *moveTracker) moved(id, from, to string) {
	s := t.m[id]
	if s == nil {
		s = &streamMem{}
		t.m[id] = s
	}
	if s.from != from {
		s.backs = nil
	}
	s.last, s.from = to, from
}

// seen: the stream is on a sink that is not an output with an equalizer.
func (t *moveTracker) seen(id, sink string) {
	if s := t.m[id]; s != nil {
		s.last = sink
		return
	}
	t.m[id] = &streamMem{last: sink}
}

func (t *moveTracker) giveUp(id string) {
	if s := t.m[id]; s != nil {
		s.gaveUp = true
		return
	}
	t.m[id] = &streamMem{gaveUp: true}
}

// forget drops the streams that no longer exist.
func (t *moveTracker) forget(present map[string]bool) {
	for id := range t.m {
		if !present[id] {
			delete(t.m, id)
		}
	}
}

func (t *moveTracker) reset() { clear(t.m) }

// resetRouting forgets every stream and stalled equalizer, for a
// (re)started sound service.
func resetRouting() {
	routeMu.Lock()
	tracker.reset()
	clear(pausedEq)
	clear(displaced)
	publishPaused()
	looks.calm(false)
	routeMu.Unlock()
}
