package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSoundCallsBefore(t *testing.T) {
	lists := map[string]string{
		"list short sinks":   "0\tsink.a\tm\n4\tsink.b\tm\n",       // 5 came, 3 of them went
		"list short sources": "0\tsink.a.monitor\tm\n",             // 1 came
		"list short cards":   "0\tdroid_card.primary\tm\n2\tx\n\n", // 3 came, 1 went
	}
	got, ok := soundCallsBefore(func(a ...string) (string, error) { return lists[strings.Join(a, " ")], nil })
	if want := soundStartCalls + 8 + 1 + 4; !ok || got != want {
		t.Errorf("got %d %v, want %d", got, ok, want)
	}
}

func TestSoundCountEvents(t *testing.T) {
	c := &soundCount{path: filepath.Join(t.TempDir(), "run")}
	c.begin(time.Unix(100, 0), 10)
	for _, l := range []string{
		"Event 'new' on sink #9", "Event 'remove' on sink #9", "Event 'new' on source #3", "Event 'remove' on card #1", "Event 'change' on card #2",
		// none of these is told to the policy
		"Event 'change' on sink #9", "Event 'new' on sink-input #4", "Event 'remove' on source-output #4", "Event 'new' on client #7", "Event 'change' on source #3",
	} {
		c.event(l)
	}
	if got := c.calls(); got != 15 {
		t.Errorf("counted %d, want 15", got)
	}
}

func TestSoundAdviceOncePerRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run")
	c := &soundCount{path: path}
	if c.due() || c.advised() {
		t.Error("nothing is known yet")
	}
	c.begin(time.Unix(100, 0), soundAdviceAt-1)
	if c.due() || c.advised() {
		t.Error("too early")
	}
	c.event("Event 'new' on sink #9")
	if !c.due() || c.due() {
		t.Error("tell exactly once")
	}
	if !c.advised() {
		t.Error("the app goes on showing it")
	}
	// the service restarts, the sound service does not
	c = &soundCount{path: path}
	c.begin(time.Unix(100, 0), 20)
	if c.due() || c.calls() != soundAdviceAt || !c.advised() {
		t.Errorf("still the same run: %d calls", c.calls())
	}
	c.untell() // the notification could not be shown
	if !c.due() {
		t.Error("then it is still to be told")
	}
	c.begin(time.Unix(200, 0), 20)
	if c.due() || c.advised() || c.calls() != 20 {
		t.Errorf("a new run starts afresh: %d calls", c.calls())
	}
	// nobody knows which run this is: once per run cannot be kept
	c.begin(time.Time{}, 1000)
	if c.due() || c.advised() {
		t.Error("an unknown run")
	}
}

func TestSoundStuck(t *testing.T) {
	quick := 200 * time.Millisecond
	for _, c := range []struct {
		why   string
		took  time.Duration
		link  bool
		calls int
		want  bool
	}{
		{"refused at once, BlueZ is fine, long run", quick, true, 450, true},
		{"the device hangs", 6 * time.Second, true, 450, false},
		{"BlueZ does not answer, or the device went away", quick, false, 450, false},
		{"the sound service has just started", quick, true, 60, false},
	} {
		if got := soundStuck(c.took, c.link, c.calls); got != c.want {
			t.Errorf("%s: %v", c.why, got)
		}
	}
}
