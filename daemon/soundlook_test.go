package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sfeq/internal/eqroute"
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
		{"with its event", "Event 'change' on sink-input #5", looksQuiet + 10*time.Second},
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
	at = at.Add(looksKeep + looksMore)
	want("too old", 1)
	during = func() { l.event("Event 'change' on sink #7"); during = nil }
	at = at.Add(looksKeep + looksMore)
	want("it changed while we asked", 2)
	at, fail = at.Add(looksKeep+looksMore), true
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
	lines := make(chan soundEvent, 100)
	done := make(chan bool)
	go func() { followEvents(lines); close(done) }()
	f.Lock()
	f.music = "21"
	f.Unlock()
	for range 10 {
		for _, l := range []string{"'new' on sink-input #21", "'change' on sink #3", "'change' on sink-input #21"} {
			l = "Event " + l
			lines <- looks.event(l)
		}
	}
	time.Sleep(soonRoute + soonAgain + 200*time.Millisecond)
	close(lines)
	<-done
	if n := f.questions(); n == 0 || n > 4 {
		t.Errorf("30 events of one new stream: %d questions", n)
	}
}

func init() { apart = 0 }

// placedSound is a phone where the policy starts music on the equalizer.
type placedSound struct {
	sync.Mutex
	asked   []string
	streams map[string]string // index -> group
	bt      bool
	at      time.Time
	due     []func()
}

func (p *placedSound) run(a ...string) (string, error) {
	p.Lock()
	defer p.Unlock()
	if changesSound(a) {
		return "", nil
	}
	p.asked = append(p.asked, a[len(a)-1])
	switch strings.Join(a, " ") {
	case "list sinks":
		out := "Sink #0\n\tState: IDLE\n\tName: sink.primary_output\n\tOwner Module: 1\n\tPorts:\n\t\toutput-speaker: Speaker (type: Speaker, priority: 100, available)\n\t\toutput-wired_headset: Headset (type: Headset, priority: 200, availability unknown)\n\tActive Port: output-speaker\nSink #1\n\tName: sink.deep_buffer\n\tOwner Module: 2\n" +
			"Sink #3\n\tName: sink.sfeq\n\tOwner Module: 9\n\tProperties:\n\t\tdevice.master_device = \"sink.deep_buffer\"\n\t\tsfeq.route = \"true\"\n"
		if p.bt {
			out += "Sink #7\n\tName: bluez_sink.00_00_00_00_00_01.a2dp_sink\n\tOwner Module: 11\n"
		}
		return out, nil
	case "list sink-inputs":
		out := "Sink Input #5\n\tOwner Module: 9\n\tSink: 1\n\tCorked: no\n\tProperties:\n\t\tmedia.name = \"sfeq-equalizer\"\n\t\tpolicy.group = \"internal\"\n" +
			"Sink Input #6\n\tOwner Module: 9\n\tSink: 1\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"" + eqroute.Group + "\"\n"
		for i, g := range p.streams {
			out += "Sink Input #" + i + "\n\tOwner Module: 7\n\tSink: 3\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"" + g + "\"\n"
		}
		return out, nil
	}
	return "", nil
}

// A test must not leave a question of its own running into the next one.
func init() { askRouteSoon = func() {} }

func usePlacedSound(t *testing.T) *placedSound {
	newFakeSound(t)
	// what an earlier test left to do would come along
	round = soundRound{}
	sweepAgain.Store(false)
	guardAgain.Store(false)
	routeAgain.Store(false)
	p := &placedSound{streams: map[string]string{}, at: time.Unix(5000, 0)}
	usePactl(t, p.run)
	looks.reset(func() time.Time { p.Lock(); defer p.Unlock(); return p.at })
	old := looks.after
	looks.after = func(_ time.Duration, f func()) { p.Lock(); defer p.Unlock(); p.due = append(p.due, f) }
	t.Cleanup(func() { looks.after = old })
	looks.event("Event 'new' on client #1")
	route()
	p.took()
	return p
}

func (p *placedSound) took() string {
	p.Lock()
	defer p.Unlock()
	s := strings.Join(p.asked, " ")
	p.asked = nil
	return s
}

// settle lets the time pass after which a new stream counts.
func (p *placedSound) settle() {
	p.Lock()
	due := p.due
	p.due, p.at = nil, p.at.Add(looksQuiet)
	p.Unlock()
	for _, f := range due {
		f()
	}
}

// music plays, or nothing does; as the threads of the sound service tell.
func (p *placedSound) plays(on bool) {
	state := soundSleeps
	if on {
		state = soundPlays
	}
	looks.sleep = func(time.Time) (sleepState, bool) { return state, true }
}

func (p *placedSound) pass(d time.Duration) {
	p.Lock()
	p.at = p.at.Add(d)
	p.Unlock()
}

func (p *placedSound) starts(i, group string) (when int) {
	p.Lock()
	p.streams[i] = group
	p.Unlock()
	for _, l := range []string{"'new' on sink-input #" + i, "'change' on sink-input #" + i, "'change' on sink #1", "'change' on sink #3"} {
		if e := looks.event("Event " + l); strings.Contains(l, "sink-input") {
			when = e.when
		}
	}
	return when
}

func TestASongThatStartsRightIsAskedForLater(t *testing.T) {
	p := usePlacedSound(t)
	for i := range 3 {
		if w := p.starts(fmt.Sprint(20+i), "player"); w != evWait {
			t.Fatalf("it counts at %d", w)
		}
		checkOutput()
		lookAtSound()
		inputs()
		if s := p.took(); s != "" {
			t.Fatalf("asked right after its start: %q", s)
		}
		p.settle()
		lookAtSound()
		route()
		if s := p.took(); s != "sink-inputs" {
			t.Fatalf("asked %q", s)
		}
		// it ends
		p.Lock()
		delete(p.streams, fmt.Sprint(20+i))
		p.Unlock()
		looks.event(fmt.Sprintf("Event 'remove' on sink-input #%d", 20+i))
		if n := len(inputs()); n != 2 {
			t.Fatalf("%d streams are left", n)
		}
		lookAtSound()
		if s := p.took(); s != "" {
			t.Fatalf("asked after its end: %q", s)
		}
	}
}

// A song that plays undisturbed is never the subject of a question, however
// long it is; what waited is asked for when nothing plays any more.
func TestNoQuestionWhileMusicPlays(t *testing.T) {
	p := usePlacedSound(t)
	defer func() { looks.sleep = func(time.Time) (sleepState, bool) { return sleepUnknown, false } }()
	p.plays(true)
	round.n = 0
	sweepAgain.Store(true)
	for song := range 60 {
		if song%2 == 0 {
			p.starts(fmt.Sprint(20+song), "player")
		} else { // paused, or the output with several ports wakes up for a tone
			looks.event(fmt.Sprintf("Event 'change' on sink-input #%d", 19+song))
			looks.event("Event 'change' on sink #0")
		}
		for range 36 { // 3 minutes
			p.pass(soundLook)
			lookAtSound()
			_, _ = api{}.State()
		}
	}
	if s := p.took(); strings.Contains(s, "sink") {
		t.Errorf("asked in 3 hours of music: %q", s)
	}
	p.plays(false)
	for range 6 {
		p.pass(soundLook)
		lookAtSound()
	}
	if s := p.took(); strings.Count(s, "sink-inputs") != 1 || strings.Count(s, "sinks") != 1 {
		t.Errorf("asked when it is silent: %q", s)
	}
	for range 60 {
		p.pass(soundLook)
		lookAtSound()
	}
	if s := p.took(); strings.Contains(s, "sink") {
		t.Errorf("and again: %q", s)
	}
}

// A phone whose outputs never sleep, as far as it was seen, is still looked at.
func TestOutputsThatNeverSleep(t *testing.T) {
	p := usePlacedSound(t)
	defer func() { looks.sleep = func(time.Time) (sleepState, bool) { return sleepUnknown, false } }()
	looks.sleep = func(time.Time) (sleepState, bool) { return soundPlays, false }
	p.starts("20", "player")
	p.pass(looksLong - time.Minute)
	lookAtSound()
	if s := p.took(); strings.Contains(s, "sink") {
		t.Errorf("too early: %q", s)
	}
	p.pass(time.Minute)
	lookAtSound()
	if s := p.took(); !strings.Contains(s, "sink-inputs") {
		t.Errorf("never: %q", s)
	}
}

// On a Bluetooth device a new stream has to be moved: that counts at once, and
// a change right after it. What happens to it later waits.
func TestStreamsOnABluetoothDevice(t *testing.T) {
	p := usePlacedSound(t)
	defer func() { looks.sleep = func(time.Time) (sleepState, bool) { return sleepUnknown, false } }()
	p.plays(true)
	p.Lock()
	p.bt = true
	p.Unlock()
	looks.event("Event 'new' on sink #7")
	route()
	p.pass(looksBusy)
	p.took()
	if e := looks.event("Event 'new' on sink-input #20"); e.when != evSoon {
		t.Errorf("a new one waits: %d", e.when)
	}
	if e := looks.event("Event 'change' on sink-input #20"); e.when != evSoon {
		t.Errorf("a new one that changes waits: %d", e.when)
	}
	inputs()
	p.took()
	p.pass(looksBusy)
	if e := looks.event("Event 'change' on sink-input #20"); e.when != evWait {
		t.Errorf("an older one does not: %d", e.when)
	}
	for range 100 {
		p.pass(soundLook)
		lookAtSound()
	}
	if s := p.took(); strings.Contains(s, "sink") {
		t.Errorf("asked: %q", s)
	}
}

// The silence before the first song is seen, so the song is believed after
// 30 minutes too.
func TestSilenceBeforeTheFirstSong(t *testing.T) {
	p := usePlacedSound(t)
	defer func() { looks.sleep = func(time.Time) (sleepState, bool) { return sleepUnknown, false } }()
	pid := "6"
	wakes := map[string]int64{"8": 0, "9": 0, "10": 0}
	s := &soundThreads{read: func() (string, map[string]int64, bool) { return pid, maps.Clone(wakes), pid != "" }}
	looks.sleep = func(time.Time) (sleepState, bool) { return soundSleeps, false }
	for i := range 24 {
		switch i {
		case 6:
			looks.sleep = s.look // nothing waits any more that would make it look
		case 12: // the sound service restarts
			looks.changed(false)
			pid = ""
		case 14:
			looks.event("Event 'new' on client #1")
			pid = "7"
		}
		p.pass(soundLook)
		lookAtSound()
	}
	p.starts("20", "player")
	p.took()
	for range 80 * 12 {
		p.pass(soundLook)
		wakes["8"] += 120
		lookAtSound()
	}
	if s := p.took(); strings.Contains(s, "sink") {
		t.Errorf("asked in 80 minutes of music: %q", s)
	}
}

func TestSoundThreads(t *testing.T) {
	now, pid := time.Unix(1000, 0), "7"
	wakes, ok := map[string]int64{"8": 100, "9": 5, "10": 0}, true
	s := &soundThreads{read: func() (string, map[string]int64, bool) { return pid, maps.Clone(wakes), ok }}
	// all threads wake up, and the output that plays more often
	look := func(why string, after time.Duration, all, more int64, want sleepState, trusted bool) {
		t.Helper()
		now = now.Add(after)
		for k := range wakes {
			wakes[k] += all
		}
		wakes["8"] += more
		if st, tr := s.look(now); st != want || tr != trusted {
			t.Errorf("%s: %v %v, want %v %v", why, st, tr, want, trusted)
		}
	}
	look("the first look", 0, 0, 0, soundPlays, false)
	look("too soon to tell", time.Second, 0, 0, soundPlays, false)
	look("music", 5*time.Second, 0, 120, soundPlays, false)
	look("music, and it is woken", 5*time.Second, 30, 120, soundPlays, false)
	look("the phone tries to sleep", 5*time.Second, 70, 1, soundSleeps, true)
	look("nothing at all", 5*time.Second, 0, 0, soundSleeps, true)
	look("an output without a device", 5*time.Second, 0, 3, soundSleeps, true)
	look("a song began a moment ago", 5*time.Second, 6, 12, soundPlays, true)
	look("asleep", 5*time.Second, 0, 0, soundSleeps, true)
	look("a song began since, asked again soon", time.Second, 0, 25, soundPlays, true)
	look("the last look is long ago", sleepMost+time.Second, 0, 0, soundPlays, true)
	look("asleep again", 5*time.Second, 0, 0, soundSleeps, true)
	wakes["11"] = 0
	look("a new thread", 5*time.Second, 0, 0, soundPlays, true)
	pid = "12"
	look("another sound service", 5*time.Second, 0, 0, soundPlays, false)
	delete(wakes, "11")
	delete(wakes, "10")
	look("none to compare with", 5*time.Second, 0, 0, sleepUnknown, false)
	ok = false
	look("it cannot be read", 5*time.Second, 0, 0, sleepUnknown, false)
}

// Read on a Jolla phone: the outputs' threads each second, and how much more
// often the one that played woke up; silence, a song of 45 s, its end.
func TestSoundThreadsOfAPhone(t *testing.T) {
	all := []int64{14, 8, 6, 10, 2, 10, 2, 2, 0, 14, 12, 14, 2}
	over := []int64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 43, 27, 25, 24, 25, 28, 23, 26, 24, 23, 26, 24, 26, 24, 24, 24, 25, 24, 23, 27, 23, 27, 37, 25, 27, 23, 28, 25, 54, 28, 27, 25, 24, 35, 31, 33, 31, 25, 26, 24, 25, 23, 24, 25, 31, 38, 6, 0, 0, 0, 0, 0, 0, 0}
	for start := range 5 { // whenever the regular look comes
		w := map[string]int64{"deep": 0, "primary": 0, "null": 0}
		s := &soundThreads{read: func() (string, map[string]int64, bool) { return "7", maps.Clone(w), true }}
		for sec, o := range over {
			for k := range w {
				if sec < len(all) {
					w[k] += all[sec]
				}
			}
			w["deep"] += o
			if sec%5 != start {
				continue
			}
			got, _ := s.look(time.Unix(int64(1000+sec), 0))
			if want := map[bool]sleepState{true: soundPlays, false: soundSleeps}[sec-start == 0 || sec >= 12 && sec < 58+5]; got != want && !(sec >= 58 && got == soundSleeps) {
				t.Errorf("look at second %d: %v, want %v", sec, got, want)
			}
		}
	}
}

// The equalizer goes on before the second look, whose answer is a kept one.
func TestAnEqualizerThatGoesOnIsLeftAlone(t *testing.T) {
	f := useFakeSound(t)
	f.Lock()
	f.eqCorked = true
	f.Unlock()
	looks.stale("sink-inputs")
	f.rounds(1)
	f.Lock()
	f.eqCorked = false
	f.Unlock()
	f.rounds(4)
	if a := f.actions(); a != "" {
		t.Errorf("did %q", a)
	}
}

func TestSwitchingOffAsksNothing(t *testing.T) {
	p := usePlacedSound(t)
	routeMu.Lock()
	releaseStreams()
	routeMu.Unlock()
	if s := p.took(); s != "" {
		t.Errorf("asked: %q", s)
	}
}

func TestReadSoundThreads(t *testing.T) {
	d := t.TempDir()
	put := func(name, s string) {
		p := filepath.Join(d, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, ok := readSoundThreads(d, d); ok {
		t.Error("no sound service")
	}
	put("pid", "7\n")
	put("7/task/7/status", "Name:\tpulseaudio\nvoluntary_ctxt_switches:\t99999\nnonvoluntary_ctxt_switches:\t3\n")
	put("7/task/8/status", "Name:\tdroid-sink\nvoluntary_ctxt_switches:\t1234\nnonvoluntary_ctxt_switches:\t77\n")
	// on the Jolla one more with the program's name, that never rests
	put("7/task/9/status", "Name:\tpulseaudio\nvoluntary_ctxt_switches:\t55555\nnonvoluntary_ctxt_switches:\t3\n")
	pid, w, ok := readSoundThreads(d, d)
	if !ok || pid != "7" || len(w) != 1 || w["8"] != 1234 {
		t.Errorf("%q %v %v", pid, w, ok)
	}
	put("7/task/8/status", "Name:\tdroid-sink\n")
	if _, _, ok := readSoundThreads(d, d); ok {
		t.Error("a kernel that does not count")
	}
}

// One song after another: nothing is asked until none has started for a while.
func TestSongAfterSong(t *testing.T) {
	p := usePlacedSound(t)
	for i := range 40 {
		p.starts(fmt.Sprint(20+i), "player")
		p.Lock()
		p.at = p.at.Add(looksQuiet - time.Second)
		due := p.due
		p.due = nil
		p.Unlock()
		for _, f := range due {
			f()
		}
		lookAtSound()
	}
	if s := p.took(); s != "sink-inputs sink-inputs" { // once in 2 minutes
		t.Errorf("asked: %q", s)
	}
	p.settle()
	lookAtSound()
	if s := p.took(); s != "sink-inputs" {
		t.Errorf("asked then: %q", s)
	}
	// and later one at a time
	p.Lock()
	p.at = p.at.Add(looksLong)
	p.Unlock()
	for range 4 {
		lookAtSound()
		if s := p.took(); strings.Contains(s, " ") {
			t.Errorf("together: %q", s)
		}
	}
}

func TestWhatMakesANewStreamCountAtOnce(t *testing.T) {
	for _, l := range []string{"'new' on source-output #4", "'change' on module #12", "'change' on card #0", "'new' on sink #9", "'remove' on sink #9"} {
		t.Run(l+" after it", func(t *testing.T) {
			p := usePlacedSound(t)
			p.starts("20", "aliencall")
			if e := looks.event("Event " + l); e.when != evNow {
				t.Errorf("the stream goes on waiting: %d", e.when)
			}
			if inputs(); !strings.Contains(p.took(), "sink-inputs") {
				t.Error("not asked")
			}
		})
		t.Run(l+" before it", func(t *testing.T) {
			p := usePlacedSound(t)
			looks.event("Event " + l)
			if w := p.starts("20", "aliencall"); w != evSoon {
				t.Errorf("the stream waits: %d", w)
			}
		})
	}
	t.Run("a recording", func(t *testing.T) {
		p := usePlacedSound(t)
		looks.event("Event 'new' on source-output #4")
		p.settle()
		p.settle()
		if w := p.starts("20", "aliencall"); w != evSoon {
			t.Errorf("the stream waits: %d", w)
		}
		looks.event("Event 'remove' on source-output #4")
		if w := p.starts("21", "player"); w != evWait {
			t.Errorf("after it: %d", w)
		}
	})
	t.Run("Bluetooth", func(t *testing.T) {
		p := usePlacedSound(t)
		p.bt = true
		looks.event("Event 'new' on sink #7")
		_, _, _ = soundState()
		looks.calm(startsRight())
		p.settle()
		p.settle()
		if w := p.starts("20", "player"); w != evSoon {
			t.Errorf("the stream waits: %d", w)
		}
	})
}

func TestBlock(t *testing.T) {
	const out = "Sink #1\n\tName: a\nSink #11\n\tName: b\n\nSink #2\n\tName: c\n"
	for idx, want := range map[string]string{"1": "Sink #1\n\tName: a\n", "11": "Sink #11\n\tName: b\n\n", "2": "Sink #2\n\tName: c\n", "3": ""} {
		from, to, ok := block(out, "Sink #"+idx)
		if ok != (want != "") || ok && out[from:to] != want {
			t.Errorf("%s: %q %v", idx, out[from:to], ok)
		}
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
