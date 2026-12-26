package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSound is a sound service: it answers from state, counts the questions
// and sends the events the real one sends.
type fakeSound struct {
	sync.Mutex
	asked, did []string
	music      string // the player's stream, "": none
	eqCorked   bool
	onOutput   bool // the player's stream is on the output itself
	down       bool
	at         time.Time
}

func (f *fakeSound) run(a ...string) (string, error) {
	f.Lock()
	defer f.Unlock()
	if f.down {
		return "", errors.New("no answer")
	}
	if changesSound(a) {
		f.did = append(f.did, strings.Join(a, " "))
		if a[0] == "move-sink-input" {
			f.onOutput = a[2] == "sink.deep_buffer"
		}
		return "", nil
	}
	f.asked = append(f.asked, strings.Join(a, " "))
	switch strings.Join(a, " ") {
	case "list sinks":
		return "Sink #1\n\tName: sink.deep_buffer\n\tOwner Module: 2\nSink #3\n\tName: sink.sfeq\n\tOwner Module: 9\n\tProperties:\n\t\tdevice.master_device = \"sink.deep_buffer\"\n", nil
	case "list sink-inputs":
		cork, on := "no", "3"
		if f.eqCorked {
			cork = "yes"
		}
		if f.onOutput {
			on = "1"
		}
		out := "Sink Input #5\n\tOwner Module: 9\n\tSink: 1\n\tCorked: " + cork + "\n\tProperties:\n\t\tmedia.name = \"sfeq-equalizer\"\n\t\tpolicy.group = \"internal\"\n"
		if f.music != "" {
			out += "Sink Input #" + f.music + "\n\tOwner Module: 7\n\tSink: " + on + "\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
		}
		return out, nil
	}
	return "", nil
}

func (f *fakeSound) questions() int {
	f.Lock()
	defer f.Unlock()
	n := len(f.asked)
	f.asked = nil
	return n
}

func (f *fakeSound) actions() string {
	f.Lock()
	defer f.Unlock()
	return strings.Join(f.did, "; ")
}

// newFakeSound: music plays through the equalizer, everything is settled.
func newFakeSound(t *testing.T) *fakeSound {
	useTempSettings(t, settings{Enabled: true})
	f := &fakeSound{music: "20", at: time.Unix(1000, 0)}
	usePactl(t, f.run)
	looks.reset(func() time.Time { f.Lock(); defer f.Unlock(); return f.at })
	routeMu.Lock()
	defer routeMu.Unlock()
	oldRound, oldGate, oldStalls := round, gate, stalls
	round, gate, stalls = soundRound{}, routeGate{on: true}, stallWatch{}
	clear(pausedEq)
	tracker.reset()
	t.Cleanup(func() {
		time.Sleep(20 * time.Millisecond) // what was started beside
		routeMu.Lock()
		defer routeMu.Unlock()
		looks.reset(time.Now)
		round, gate, stalls = oldRound, oldGate, oldStalls
		clear(pausedEq)
		tracker.reset()
	})
	return f
}

// usePactl answers pactl in this test.
func usePactl(t *testing.T, f func(...string) (string, error)) {
	old := fakePactl.Swap(&f)
	t.Cleanup(func() { fakePactl.Store(old) })
}

func useFakeSound(t *testing.T) *fakeSound {
	f := newFakeSound(t)
	looks.event("Event 'new' on client #1")
	f.rounds(12)
	f.questions()
	return f
}

// rounds of the regular look, soundLook apart.
func (f *fakeSound) rounds(n int) {
	for range n {
		f.Lock()
		f.at = f.at.Add(soundLook)
		f.Unlock()
		lookAtSound()
	}
}

func TestNoQuestionsWithoutAChange(t *testing.T) {
	f := useFakeSound(t)
	api{}.State()
	f.questions()
	f.rounds(12) // a minute
	for range 15 {
		api{}.State() // and the app is open
	}
	if n := f.questions(); n != 0 {
		t.Errorf("steady music: %d questions in a minute", n)
	}
	f.rounds(int(looksKeep / soundLook))
	if n := f.questions(); n == 0 || n > 4 {
		t.Errorf("a look now and then without an event: %d questions in %v", n, looksKeep)
	}
}

// The fault the watchdog is for: music goes into the equalizer, its own
// stream is stopped.
func TestSilentEqualizerIsFoundInTime(t *testing.T) {
	for _, c := range []struct {
		name  string
		event string
		max   time.Duration
	}{
		{"with its event", "Event 'change' on sink-input #5", 10 * time.Second},
		{"the event was lost", "", looksKeep + 10*time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := useFakeSound(t)
			f.Lock()
			f.eqCorked = true
			f.Unlock()
			if c.event != "" {
				looks.event(c.event)
			}
			took := time.Duration(0)
			for ; !strings.Contains(f.actions(), "move-sink-input 20 sink.deep_buffer"); took += soundLook {
				if took > c.max {
					t.Fatalf("not found within %v: %q", c.max, f.actions())
				}
				f.rounds(1)
			}
			t.Logf("found after %v", took)
		})
	}
}

func TestLooksAreSharedUntilSomethingChanges(t *testing.T) {
	asked, fail, at := 0, false, time.Unix(0, 0)
	var during func()
	l := newSoundLooks(func(string) (string, error) {
		asked++
		if during != nil {
			during()
		}
		if fail {
			return "", errors.New("no answer")
		}
		return fmt.Sprint(asked), nil
	}, func() time.Time { return at })
	want := func(why string, n int) {
		t.Helper()
		l.list("sinks")
		l.list("sinks")
		if asked != n {
			t.Errorf("%s: asked %d times, want %d", why, asked, n)
		}
		asked = 0
	}
	want("the events do not come in", 2)
	l.event("Event 'new' on client #7")
	want("they do", 1)
	want("nothing new", 0)
	l.event("Event 'change' on sink-input #7")
	want("something else changed", 0)
	l.event("Event 'change' on sink #7")
	want("an output changed", 1)
	l.changed(true)
	want("we changed something", 1)
	at = at.Add(looksKeep)
	want("too old", 1)
	during = func() { l.event("Event 'change' on sink #7"); during = nil }
	at = at.Add(looksKeep)
	want("it changed while we asked", 2)
	at, fail = at.Add(looksKeep), true
	want("no answer is not kept", 2)
	if _, ok := l.news(); ok {
		t.Error("after a question without an answer the regular look goes on")
	}
	fail = false
	want("it answers again", 1)
	l.changed(false)
	want("the events ended", 2)
}

func TestEventsAreAnsweredTogether(t *testing.T) {
	f := useFakeSound(t)
	lines := make(chan string, 100)
	done := make(chan bool)
	go func() { followEvents(lines); close(done) }()
	f.Lock()
	f.music = "21"
	f.Unlock()
	for range 10 {
		for _, l := range []string{"'new' on sink-input #21", "'change' on sink #3", "'change' on sink-input #21"} {
			l = "Event " + l
			looks.event(l)
			lines <- l
		}
	}
	time.Sleep(soonRoute + soonAgain + 200*time.Millisecond)
	close(lines)
	<-done
	if n := f.questions(); n == 0 || n > 4 {
		t.Errorf("30 events of one new stream: %d questions", n)
	}
}

func TestJobsNeverOverlap(t *testing.T) {
	var mu sync.Mutex
	slow, quick := 0, 0
	hold := make(chan bool)
	ticks := make(chan time.Time)
	go runJobs([]*job{
		newJob(time.Second, func() { mu.Lock(); slow++; mu.Unlock(); <-hold }),
		newJob(2*time.Second, func() { mu.Lock(); quick++; mu.Unlock() }),
	}, ticks)
	for s := range 10 {
		ticks <- time.Unix(int64(s), 0)
		time.Sleep(5 * time.Millisecond)
	}
	close(ticks)
	mu.Lock()
	defer mu.Unlock()
	close(hold)
	if slow != 1 || quick != 5 {
		t.Errorf("the one that hangs ran %d times, the other %d times", slow, quick)
	}
}

// While the sound service hangs, those who wait for the same answer do not
// each ask again, and what was there is still there.
func TestNoAnswerIsShared(t *testing.T) {
	var mu sync.Mutex
	asked, down := 0, false
	l := newSoundLooks(func(string) (string, error) {
		mu.Lock()
		asked++
		no := down
		mu.Unlock()
		if no {
			time.Sleep(100 * time.Millisecond)
			return "", errors.New("timeout")
		}
		return "Sink #1", nil
	}, time.Now)
	l.last("sinks")
	mu.Lock()
	asked, down = 0, true
	mu.Unlock()
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			if got := l.last("sinks"); got != "Sink #1" {
				t.Errorf("%q", got)
			}
		})
	}
	all.Wait()
	if asked > 2 {
		t.Errorf("asked %d times", asked)
	}
}
