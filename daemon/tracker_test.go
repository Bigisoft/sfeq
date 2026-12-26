package main

import (
	"testing"
	"time"
)

func TestMoveTrackerMovesNewStreamsOnce(t *testing.T) {
	tr := newMoveTracker()
	now := time.Unix(1000, 0)
	if move, _ := tr.shouldMove("7", "sink.deep_buffer", now); !move {
		t.Fatal("a new stream on the output must be moved")
	}
	// the move failed (or was not done): no retry on every change event
	if move, _ := tr.shouldMove("7", "sink.deep_buffer", now); move {
		t.Fatal("a stream must not be moved again for the same placement")
	}
}

func TestMoveTrackerGivesUpWhenThePolicyMovesItBack(t *testing.T) {
	tr := newMoveTracker()
	now := time.Unix(1000, 0)
	moves := 0
	for i := 0; i < 6; i++ {
		move, gaveUp := tr.shouldMove("7", "sink.deep_buffer", now.Add(time.Duration(i)*time.Second))
		if move {
			moves++
			tr.moved("7", "sink.deep_buffer", "sink.sfeq")
		}
		if gaveUp && i != 3 {
			t.Errorf("gave up at pass %d, want pass 3", i)
		}
	}
	// first move plus two after being moved back, then it is left alone
	if moves != 3 {
		t.Fatalf("want 3 moves, got %d", moves)
	}
}

func TestMoveTrackerForgivesSlowReturns(t *testing.T) {
	tr := newMoveTracker()
	now := time.Unix(1000, 0)
	for i := 0; i < 5; i++ {
		move, _ := tr.shouldMove("7", "sink.deep_buffer", now.Add(time.Duration(i)*40*time.Second))
		if !move {
			t.Fatalf("return %d, 40 s after the last: must still move", i)
		}
		tr.moved("7", "sink.deep_buffer", "sink.sfeq")
	}
}

func TestMoveTrackerFollowsRouteChanges(t *testing.T) {
	tr := newMoveTracker()
	now := time.Unix(1000, 0)
	step := func(i int, on string, to string) {
		t.Helper()
		move, _ := tr.shouldMove("7", on, now.Add(time.Duration(i)*time.Second))
		if !move {
			t.Fatalf("step %d: a stream the policy put on %s must be moved", i, on)
		}
		tr.moved("7", on, to)
	}
	// headphones connect and disconnect quickly, several times: each time
	// the policy puts the stream on another output, which is no fight
	for i := 0; i < 6; i += 2 {
		step(i, "bluez_sink.AA.a2dp_sink", "sink.sfeq_bt_AA")
		step(i+1, "sink.deep_buffer", "sink.sfeq")
	}
}

func TestMoveTrackerSeenOnEqAndReset(t *testing.T) {
	tr := newMoveTracker()
	now := time.Unix(1000, 0)
	tr.seen("9", "sink.sfeq")
	// a stream that started on the equalizer and was moved off it by the
	// policy is handled like one moved there
	if move, _ := tr.shouldMove("9", "sink.deep_buffer", now); !move {
		t.Fatal("must move a stream the policy took off the equalizer")
	}
	tr.giveUp("9")
	if move, _ := tr.shouldMove("9", "sink.deep_buffer", now.Add(time.Hour)); move {
		t.Fatal("a stream given up on must stay alone")
	}
	tr.forget(map[string]bool{})
	if move, _ := tr.shouldMove("9", "sink.deep_buffer", now.Add(time.Hour)); !move {
		t.Fatal("a forgotten id is a new stream")
	}
	tr.giveUp("9")
	tr.reset()
	if move, _ := tr.shouldMove("9", "sink.deep_buffer", now.Add(time.Hour)); !move {
		t.Fatal("after a reset (equalizer turned on) every stream is tried again")
	}
}
