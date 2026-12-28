package main

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type stubBluez struct{ info func() btDeviceInfo }

func (s stubBluez) lookup(string) (btDeviceInfo, error) { return s.info(), nil }

// pauseWorld is a device at Standard for which the user tapped High, which is
// proven.
type pauseWorld struct {
	sync.Mutex
	t         *testing.T
	have      string
	transport string
	group     string // of the stream that plays, "": it is paused
	starts    bool   // it goes on in the last moment before a switch
	refuse    bool
	sent      int // how often a switch was asked for
	at        time.Time
	switches  []string
	asked     int    // for the streams
	begins    string // the channel's state when it is looked at right before a switch
	looked    int    // at the channel
	run       string // soundRunID
	ends      bool   // the sound service ends in the switch
	hangs     bool   // the switch gets no answer and does not come through
}

const (
	pauseCard = "bluez_card.00_11_22_AA_BB_CC"
	pauseAddr = "00:11:22:AA:BB:CC"
)

func newPauseWorld(t *testing.T) *pauseWorld {
	newFakeSound(t)
	w := &pauseWorld{t: t, have: "sbc", transport: "active", group: "player", at: time.Unix(9000, 0)}
	usePactl(t, w.pactl)
	oldLater := checkLater
	checkLater = func(time.Duration) *time.Timer { return time.NewTimer(time.Hour) }
	old := bluez
	bluez = stubBluez{func() btDeviceInfo {
		w.Lock()
		defer w.Unlock()
		s, _ := parseSBC([]byte{0xff, 0xff, 2, 53})
		state := w.transport
		if w.looked++; w.looked > 1 && w.begins != "" {
			state = w.begins
		}
		return btDeviceInfo{Name: "Test Buds", Alias: "Test Buds", adapter: -1, caps: []sbcInfo{s}, transport: state}
	}}
	oldRun, oldSettle := soundRunID, btSettle
	soundRunID, btSettle = func() string { w.Lock(); defer w.Unlock(); return w.run }, 10*time.Millisecond
	looks.reset(func() time.Time { w.Lock(); defer w.Unlock(); return w.at })
	w.event("Event 'new' on card #1")
	btc.Lock()
	btc.seen = map[string]time.Time{pauseCard: time.Now().Add(-time.Minute)}
	btc.switched, btc.stepped, btc.trials, btc.judged = map[string]string{}, nil, nil, nil
	btc.Unlock()
	saveBtDevice(pauseAddr, func(d *btDevice) { *d = btDevice{Codec: "sbc_xq_453", Proven: []string{"sbc_xq_453"}, Told: true} })
	wantLevel(pauseAddr, "sbc_xq_453")
	t.Cleanup(func() {
		bluez, checkLater, soundRunID, btSettle = old, oldLater, oldRun, oldSettle
		looks.reset(time.Now)
		levelWaits.Store(false)
		levelTimer.Lock()
		if levelTimer.t != nil {
			levelTimer.t.Stop()
		}
		levelTimer.Unlock()
		liveBluez.connected(pauseAddr, false, time.Now())
		btc.Lock()
		btc.seen, btc.switched, btc.stepped, btc.trials, btc.judged = nil, nil, nil, nil, nil
		btc.Unlock()
		trialActive.Store(false)
		wantLevel(pauseAddr, "")
		mu.Lock()
		delete(cur.BtDevices, pauseAddr)
		mu.Unlock()
		btLive.Lock()
		btLive.st = nil
		btLive.Unlock()
	})
	return w
}

// sink is the number of the device's output, a new one after a switch.
func (w *pauseWorld) sink() string { return strconv.Itoa(4 + 10*len(w.switches)) }

func (w *pauseWorld) pactl(a ...string) (string, error) {
	w.Lock()
	defer w.Unlock()
	switch s := strings.Join(a, " "); {
	case s == "list cards":
		return "Card #1\n\tName: " + pauseCard + "\n\tProfiles:\n\t\ta2dp_sink: x\n\tActive Profile: a2dp_sink\n", nil
	case s == "list sinks":
		return strings.Replace(strings.Replace(btRouteSinks, "PROFILE", "a2dp_sink", 1), "Sink #4", "Sink #"+w.sink(), 1) + "Sink #9\n\tName: " + standinSink + "\n\tOwner Module: 42\n", nil
	case s == "list sink-inputs":
		w.asked++
		corked, group := "no", w.group
		if w.asked > 1 && w.starts {
			group = "player"
		}
		if group == "" {
			corked, group = "yes", "player"
		}
		return "Sink Input #6\n\tSink: " + w.sink() + "\n\tCorked: " + corked + "\n\tProperties:\n\t\tpolicy.group = \"" + group + "\"\n", nil
	case s == "list modules":
		return "\t\tpolicy.sink_route.target = \"bta2dp\"\n", nil
	case strings.Contains(s, "switch-codec"):
		w.sent++
		if w.ends {
			w.run = "another"
			return "", errors.New("connection lost")
		}
		if w.refuse {
			return "", errors.New("refused")
		}
		if w.hangs {
			return "", context.DeadlineExceeded
		}
		w.have = strings.Trim(a[len(a)-1], `"`)
		w.switches = append(w.switches, w.have)
	case strings.HasSuffix(s, "get-codec"):
		return `"` + w.have + "\"\n", nil
	}
	return "", nil
}

func (w *pauseWorld) event(l string) { looks.event(l) }

// quiet lets so much time pass, and looks as the timer would.
func (w *pauseWorld) quiet(d time.Duration) {
	w.Lock()
	w.at = w.at.Add(d)
	w.asked, w.looked = 0, 0
	w.Unlock()
	looks.news() // the regular look
	checkBtCodec()
}

func (w *pauseWorld) want(what, later string, switches ...string) {
	w.t.Helper()
	w.Lock()
	got := slices.Clone(w.switches)
	w.Unlock()
	if !slices.Equal(got, switches) {
		w.t.Errorf("%s: switched to %v, want %v", what, got, switches)
	}
	st := currentBtDevice()
	if st != nil {
		st.show(btDeviceRecord(pauseAddr).Codec, levelWanted(pauseAddr))
	}
	if len(switches) == 0 && (st == nil || st.Later != later) {
		w.t.Errorf("%s: the app is told %+v, want later %q", what, st, later)
	}
	if levelWaits.Load() != (later != "") {
		w.t.Errorf("%s: waits %v", what, levelWaits.Load())
	}
}

func (w *pauseWorld) pause() {
	w.Lock()
	w.group, w.transport = "", "idle"
	w.Unlock()
	w.event("Event 'change' on sink-input #6")
}

func TestASwitchWaitsForAPause(t *testing.T) {
	w := newPauseWorld(t)
	w.quiet(time.Hour)
	w.want("it plays without a pause", "sbc_xq_453")
	w.Lock()
	if w.asked != 0 {
		t.Error("the sound service was asked for the streams while music plays")
	}
	w.Unlock()
	// the next song: a short gap, in a new stream
	w.pause()
	w.quiet(3 * time.Second)
	w.want("a change of song", "sbc_xq_453")
	w.event("Event 'new' on sink-input #7")
	w.Lock()
	w.group, w.transport = "player", "active"
	w.Unlock()
	w.quiet(btPause)
	w.want("it plays again", "sbc_xq_453")
	w.pause()
	w.quiet(btPause - time.Second)
	w.want("not long enough", "sbc_xq_453")
	w.quiet(time.Second)
	w.want("a pause", "", "sbc_xq_453")
	w.quiet(time.Hour)
	w.want("once", "", "sbc_xq_453")
}

// The same as on a phone: the pause is a change of an old stream, which waits
// until the sound sleeps, and then the switch is made.
func TestThePauseIsSeenWhenTheSoundSleeps(t *testing.T) {
	w := newPauseWorld(t)
	state := soundPlays
	looks.sleep = func(time.Time) (sleepState, bool) { return state, true }
	defer func() { looks.sleep = func(time.Time) (sleepState, bool) { return sleepUnknown, false } }()
	inputs() // the kept answer: it plays
	w.quiet(time.Hour)
	w.pause()
	w.quiet(btPause)
	w.want("not known to be a pause yet", "sbc_xq_453")
	state = soundSleeps
	levelTimer.Lock()
	levelTimer.t = nil
	levelTimer.Unlock()
	lookAtSound()
	levelTimer.Lock()
	if levelTimer.t == nil {
		t.Error("nobody looks")
	}
	levelTimer.Unlock()
	w.quiet(time.Second)
	w.want("a pause", "", "sbc_xq_453")
}

func TestNoSwitchRightAfterConnecting(t *testing.T) {
	w := newPauseWorld(t)
	w.pause()
	liveBluez.connected(pauseAddr, true, time.Now().Add(-btCalm/2))
	w.quiet(time.Minute)
	w.want("just connected", "sbc_xq_453")
	liveBluez.connected(pauseAddr, true, time.Now().Add(-btCalm))
	w.quiet(time.Second)
	w.want("connected for long enough", "", "sbc_xq_453")
}

func TestNoSwitchWhileTheChannelIsBusy(t *testing.T) {
	for _, state := range []string{"pending", "active"} {
		w := newPauseWorld(t)
		w.pause()
		w.Lock()
		w.transport = state
		w.Unlock()
		w.quiet(time.Minute)
		w.want(state, "sbc_xq_453")
	}
}

func TestPlayPressedInTheLastMoment(t *testing.T) {
	w := newPauseWorld(t)
	w.pause()
	w.Lock()
	w.starts = true
	w.Unlock()
	w.quiet(btPause)
	w.want("it started", "sbc_xq_453")
	w.Lock()
	w.starts = false
	w.Unlock()
	w.pause()
	w.quiet(btPause)
	w.want("the next pause", "", "sbc_xq_453")
}

// Whatever comes of a switch, it is asked for once, and nothing else is sent.
func TestASwitchThatFails(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(w *pauseWorld)
		failed bool
	}{
		"refused":                       {func(w *pauseWorld) { w.refuse = true }, true},
		"no answer":                     {func(w *pauseWorld) { w.hangs = true }, true},
		"the sound service ended in it": {func(w *pauseWorld) { w.ends = true }, false},
	} {
		w := newPauseWorld(t)
		saveBtDevice(pauseAddr, func(d *btDevice) { d.Proven = nil })
		// known: no notification from the test
		w.pause()
		w.Lock()
		c.set(w)
		w.Unlock()
		for range 3 {
			w.quiet(time.Hour)
		}
		d := btDeviceRecord(pauseAddr)
		if w.sent != 1 || levelWanted(pauseAddr) != "" || levelWaits.Load() {
			t.Errorf("%s: asked %d times, still wanted %q", name, w.sent, levelWanted(pauseAddr))
		}
		if got := slices.Contains(d.Failed, "sbc_xq_453"); got != c.failed || !d.Forget || d.Trial != "" {
			t.Errorf("%s: %+v", name, d)
		}
		if (d.Codec == "") != c.failed {
			t.Errorf("%s: the choice is %q", name, d.Codec)
		}
	}
}

// BlueZ is asked once more when everything is ready.
func TestTheChannelStartsInTheLastMoment(t *testing.T) {
	for _, state := range []string{"pending", "active", "unknown"} {
		w := newPauseWorld(t)
		w.pause()
		w.Lock()
		w.begins = state
		w.Unlock()
		w.quiet(time.Minute)
		w.want(state, "sbc_xq_453")
		if w.sent != 0 {
			t.Errorf("%s: sent", state)
		}
		w.Lock()
		w.begins = ""
		w.Unlock()
		w.quiet(btRetry)
		w.want("it is idle again", "", "sbc_xq_453")
	}
}

// Without a tap a device goes to the chosen level that works, once in a
// connection, and only when it has been connected and quiet for longer.
func TestTheChoiceComesByItselfLater(t *testing.T) {
	w := newPauseWorld(t)
	wantLevel(pauseAddr, "")
	w.pause()
	liveBluez.connected(pauseAddr, true, time.Now().Add(-autoCalm/2))
	w.quiet(time.Hour)
	w.want("connected a short time ago", "sbc_xq_453")
	st := currentBtDevice()
	st.show("sbc_xq_453", "")
	if !st.Auto || st.Level != "sbc_xq_453" {
		t.Errorf("%+v", st)
	}
	liveBluez.connected(pauseAddr, true, time.Now().Add(-autoCalm))
	w.event("Event 'change' on sink-input #6")
	w.quiet(btPause)
	w.want("a pause that is enough for a tap", "sbc_xq_453")
	w.quiet(autoPause)
	w.want("a longer one", "", "sbc_xq_453")
	// it goes back, whatever the reason: not again in this connection
	w.Lock()
	w.have = "sbc"
	w.Unlock()
	btc.Lock()
	btc.seen = map[string]time.Time{pauseCard: time.Now().Add(-time.Hour)}
	btc.Unlock()
	w.quiet(time.Hour)
	if w.sent != 1 {
		t.Errorf("switched %d times", w.sent)
	}
}

func TestAutoLevel(t *testing.T) {
	all := map[string]int{"sbc": 328, "sbc_xq_453": 452, "sbc_xq_552": 551}
	high, highest := "sbc_xq_453", "sbc_xq_552"
	for _, c := range []struct {
		name, have string
		rec        btDevice
		rates      map[string]int
		want       string
	}{
		{"no choice", "sbc", btDevice{Proven: []string{high}}, all, ""},
		{"no choice, at a level nobody tested", highest, btDevice{}, all, ""},
		{"at the choice", high, btDevice{Codec: high, Proven: []string{high}}, all, ""},
		{"it works", "sbc", btDevice{Codec: high, Proven: []string{high}}, all, high},
		{"it has not worked yet", "sbc", btDevice{Codec: high}, all, ""},
		{"it failed", "sbc", btDevice{Codec: high, Proven: []string{high}, Failed: []string{high}}, all, ""},
		{"not offered now", "sbc", btDevice{Codec: high, Proven: []string{high}}, map[string]int{"sbc": 328}, ""},
		{"Standard was chosen", high, btDevice{Codec: "sbc", Proven: []string{high}}, nil, "sbc"},
		{"at a level that failed, never chosen", highest, btDevice{Failed: []string{highest}, Proven: []string{high}}, all, ""},
		{"at the chosen one that failed", highest, btDevice{Failed: []string{highest}, Proven: []string{high}, FailedChoice: highest}, all, "sbc"},
		{"at another one that failed", highest, btDevice{Failed: []string{high, highest}, FailedChoice: high}, all, ""},
	} {
		if got := autoLevel(c.have, c.rec, c.rates); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A choice that has not worked on the device yet needs a tap.
func TestNothingUntriedComesByItself(t *testing.T) {
	w := newPauseWorld(t)
	wantLevel(pauseAddr, "")
	saveBtDevice(pauseAddr, func(d *btDevice) { d.Proven = nil })
	w.pause()
	w.quiet(time.Hour)
	if w.sent != 0 || levelWaits.Load() {
		t.Error("switched")
	}
}

func TestDownWaitsToo(t *testing.T) {
	w := newPauseWorld(t)
	w.Lock()
	w.have = "sbc_xq_552"
	w.Unlock()
	wantLevel(pauseAddr, "sbc")
	w.quiet(time.Hour)
	w.want("it plays", "sbc")
	w.pause()
	w.quiet(btPause)
	w.want("a pause", "", "sbc")
	if d := btDeviceRecord(pauseAddr); d.Trial != "" {
		t.Errorf("%+v", d)
	}
}

// Where a switch could not keep the music nothing is switched or tried out, also
// what was under way (limited).
func TestTheQualityIsLimited(t *testing.T) {
	w := newPauseWorld(t)
	t.Cleanup(func() { limited.Store(false) })
	w.quiet(time.Hour)
	w.want("it plays", "sbc_xq_453")
	btc.Lock()
	setTrial(pauseAddr, "sbc")
	beginTrial(pauseCard, pauseAddr, "x", "sbc", 0, false)
	btc.Unlock()
	limited.Store(true)
	asked := 0
	usePactl(t, func(a ...string) (string, error) { asked++; return w.pactl(a...) })
	w.pause()
	for range 3 {
		w.quiet(time.Hour)
	}
	d := btDeviceRecord(pauseAddr)
	if w.sent != 0 || asked != 0 || anyWanted() || levelWaits.Load() || trialActive.Load() || currentBtDevice() != nil || d.Trial != "" || !d.Forget || d.Codec == "" {
		t.Errorf("sent %d, asked %d, %+v", w.sent, asked, d)
	}
	if (api{}).SetBtDeviceCodec(pauseAddr, "sbc") == nil {
		t.Error("a tap in an old notification")
	}
	limited.Store(false)
	w.quiet(time.Hour)
	w.quiet(time.Hour)
	if w.sent != 0 {
		t.Error("the old wish must not come back")
	}
}

// Whoever never chose a level for a device has one that is never switched,
// whatever it plays at and whatever was found out about it.
func TestADeviceWithoutAChoiceIsNeverSwitched(t *testing.T) {
	high, highest := "sbc_xq_453", "sbc_xq_552"
	for name, c := range map[string]struct {
		have string
		rec  btDevice
	}{
		"new":                    {"sbc", btDevice{}},
		"new, at a higher level": {high, btDevice{}},
		"a level has passed":     {"sbc", btDevice{Proven: []string{high, highest}}},
		"at one that failed":     {highest, btDevice{Failed: []string{highest}, Proven: []string{high}, Forget: true}},
		"all failed":             {high, btDevice{Failed: []string{high, highest}, Forget: true}},
	} {
		w := newPauseWorld(t)
		wantLevel(pauseAddr, "")
		c.rec.Told = true
		saveBtDevice(pauseAddr, func(d *btDevice) { *d = c.rec })
		w.Lock()
		w.have = c.have
		w.Unlock()
		// it fails while it plays, without a choice
		if c.have != "sbc" {
			failLevel(pauseAddr, c.have)
		}
		w.pause()
		liveBluez.connected(pauseAddr, true, time.Now().Add(-time.Hour))
		for range 3 {
			w.quiet(time.Hour)
		}
		if st := currentBtDevice(); w.sent != 0 || levelWaits.Load() || st == nil || st.auto != "" {
			t.Errorf("%s: switched %d times, %+v", name, w.sent, st)
		}
	}
}

// An early look may get no answer: the step still comes. One that waits already
// is not lost by it either.
func TestAnEarlyLookWithoutAnAnswer(t *testing.T) {
	for _, waited := range []bool{false, true} {
		for what, spoil := range map[string]func(*btDeviceInfo) error{
			"an error":   func(*btDeviceInfo) error { return errors.New("timeout") },
			"no answers": func(i *btDeviceInfo) error { i.caps = nil; return nil },
		} {
			w := newPauseWorld(t)
			wantLevel(pauseAddr, "")
			liveBluez.connected(pauseAddr, true, time.Now().Add(-autoCalm/2))
			w.pause()
			if waited {
				w.quiet(time.Hour)
				w.want("waits", "sbc_xq_453")
			}
			good := bluez
			bluez = spoilt{good, spoil}
			btc.Lock()
			btc.again = time.Time{}
			btc.Unlock()
			looked := 0
			checkLater = func(time.Duration) *time.Timer { looked++; return time.NewTimer(time.Hour) }
			w.quiet(time.Hour)
			if looked == 0 || w.sent != 0 {
				t.Errorf("%s, waited %v: looks again %d times, sent %d", what, waited, looked, w.sent)
			}
			bluez = good
			liveBluez.connected(pauseAddr, true, time.Now().Add(-autoCalm))
			w.quiet(time.Hour)
			w.want("then", "", "sbc_xq_453")
		}
	}
}

type spoilt struct {
	bluezSource
	spoil func(*btDeviceInfo) error
}

func (s spoilt) lookup(addr string) (btDeviceInfo, error) {
	i, _ := s.bluezSource.lookup(addr)
	return i, s.spoil(&i)
}

// The user taps another level just before a switch without a tap.
func TestATapRightBeforeTheStep(t *testing.T) {
	w := newPauseWorld(t)
	wantLevel(pauseAddr, "")
	lookup, n := bluez.(stubBluez), 0
	bluez = stubBluez{func() btDeviceInfo {
		if n++; n > 1 {
			saveBtDevice(pauseAddr, func(d *btDevice) { d.Codec = "sbc" })
		}
		return lookup.info()
	}}
	liveBluez.connected(pauseAddr, true, time.Now().Add(-time.Hour))
	w.pause()
	if w.quiet(time.Hour); w.sent != 0 || n < 2 {
		t.Errorf("sent %d, looked %d times", w.sent, n)
	}
}

// The user chose a level that then failed: the device leaves it when it comes
// back at it. Taking the choice back ends that.
func TestAFailedChoiceIsLeft(t *testing.T) {
	for _, back := range []bool{false, true} {
		w := newPauseWorld(t)
		if failLevel(pauseAddr, "sbc_xq_453"); btDeviceRecord(pauseAddr).Codec != "" {
			t.Fatal("still chosen")
		}
		if back {
			_ = (api{}).SetBtDeviceCodec(pauseAddr, "")
		}
		wantLevel(pauseAddr, "")
		w.Lock()
		w.have = "sbc_xq_453"
		w.Unlock()
		w.pause()
		liveBluez.connected(pauseAddr, true, time.Now().Add(-time.Hour))
		if w.quiet(time.Hour); back && w.sent != 0 || !back && !slices.Equal(w.switches, []string{"sbc"}) {
			t.Errorf("taken back %v: %v", back, w.switches)
		}
	}
}

func TestAWishEndsWithTheConnection(t *testing.T) {
	w := newPauseWorld(t)
	saveBtDevice(pauseAddr, func(d *btDevice) { d.Proven = nil }) // or it would come by itself
	w.quiet(time.Hour)
	w.want("it plays", "sbc_xq_453")
	usePactl(t, func(a ...string) (string, error) {
		if strings.Join(a, " ") == "list cards" {
			return "", nil
		}
		return w.pactl(a...)
	})
	looks.changed(true)
	checkBtCodec()
	usePactl(t, w.pactl)
	looks.changed(true)
	btc.Lock()
	btc.seen = map[string]time.Time{pauseCard: time.Now().Add(-time.Minute)}
	btc.Unlock()
	w.pause()
	w.quiet(time.Hour)
	if w.sent != 0 {
		t.Error("it surprised the user in a later connection")
	}
}

func TestNoSwitchInACallOrWithoutTheDevice(t *testing.T) {
	w := newPauseWorld(t)
	w.Lock()
	w.group, w.transport = "othercall", "idle"
	w.Unlock()
	w.event("Event 'change' on card #1")
	w.quiet(time.Hour)
	if w.switches != nil {
		t.Error("switched in a call")
	}
	usePactl(t, func(a ...string) (string, error) { return "", nil })
	looks.changed(true)
	checkBtCodec()
	if levelWaits.Load() || currentBtDevice() != nil {
		t.Error("the device is gone, and it still waits")
	}
}

// Music on the phone's speaker, with the device only connected.
func TestMusicElsewhereIsLeftAlone(t *testing.T) {
	f := newFakeAudio()
	f.where = map[string]string{"20": "7"} // the equalizer's own stream
	pl := &fakePlayers{playing: []string{"p"}}
	o := pl.ops(f)
	o.pactl = func(a ...string) (string, error) {
		out, err := f.pactl(a...)
		if strings.Join(a, " ") == "list sink-inputs" { // and a player on the phone
			out += "Sink Input #23\n\tOwner Module: 3\n\tSink: 0\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
		}
		return out, err
	}
	_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btGone, f.btIdx = true, "x"; return nil })
	if len(pl.log) != 0 || slices.ContainsFunc(f.log, func(l string) bool { return strings.HasPrefix(l, "move 23 ") }) {
		t.Errorf("players %v, streams %v", pl.log, f.where)
	}
}

func TestNoAnswerDoesNotEndTheWait(t *testing.T) {
	w := newPauseWorld(t)
	w.quiet(time.Hour)
	w.want("it plays", "sbc_xq_453")
	usePactl(t, func(a ...string) (string, error) {
		if a[len(a)-1] == "get-codec" {
			return "", errors.New("no answer")
		}
		return w.pactl(a...)
	})
	w.quiet(time.Second)
	w.want("no answer", "sbc_xq_453")
	usePactl(t, w.pactl)
	w.pause()
	w.quiet(btPause)
	w.want("the next pause", "", "sbc_xq_453")
}

// A choice is not lost when the sound service does not answer just then.
func TestATapWithoutAnAnswer(t *testing.T) {
	w := newPauseWorld(t)
	for _, what := range []string{"get-codec", "cards"} {
		btc.Lock()
		btc.again = time.Time{}
		btc.Unlock()
		wantLevel(pauseAddr, "sbc_xq_453")
		usePactl(t, func(a ...string) (string, error) {
			if a[len(a)-1] == what {
				return "", errors.New("no answer")
			}
			return w.pactl(a...)
		})
		looks.stale("cards")
		w.quiet(0)
		btc.Lock()
		if !btc.again.After(time.Now()) {
			t.Errorf("no answer to %s: nobody looks again", what)
		}
		btc.Unlock()
	}
}

// While the adapter sends what the level needs, nobody is asked.
func TestATrialThatFlows(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := newTrial(pauseAddr, "x", "sbc_xq_453", now)
	play := trialView{present: true, player: true, running: true, txOK: true, tx: 1000}
	tr.see(play, now)
	rate := levelKbps["sbc_xq_453"] * 1000 / 8 // bytes a second
	for name, c := range map[string]struct {
		tx   int64
		gap  time.Duration
		want bool
	}{
		"flows":            {1000 + 2*rate, 2 * time.Second, true},
		"a weak link":      {1000 + rate, 2 * time.Second, true},
		"hardly anything":  {1000 + rate/4, 2 * time.Second, false},
		"nothing":          {1000, 2 * time.Second, false},
		"looked long ago":  {1000 + 5*rate, 20 * time.Second, true},
		"nothing since":    {1000, 20 * time.Second, false},
		"at the same time": {1000 + rate, 0, false},
	} {
		if v, ok := tr.flowing(c.tx, now.Add(c.gap)); ok != c.want || ok && v.tx != c.tx {
			t.Errorf("%s: %v %+v", name, ok, v)
		}
	}
	tr.see(trialView{present: true, txOK: true}, now)
	if _, ok := tr.flowing(1000+2*rate, now.Add(2*time.Second)); ok {
		t.Error("nothing played")
	}
}

// The level only waits for its pause: an event in the music, long after the last
// look, asks for no streams.
func TestATrialLongAfterTheLastLook(t *testing.T) {
	w := newPauseWorld(t)
	old := sentBy
	defer func() { sentBy = old }()
	sent, rate := int64(1000), levelKbps["sbc_xq_453"]*1000/8
	sentBy = func(int) (int64, bool) { return sent, true }
	btc.Lock()
	beginTrial(pauseCard, pauseAddr, "x", "sbc_xq_453", 0, false)
	trialAfter.Store(false)
	trialPlays.Store(false)
	tr := btc.trials[pauseCard]
	tr.sounded, tr.last = true, time.Now().Add(-time.Minute)
	tr.before = trialView{present: true, player: true, running: true, txOK: true, tx: 1000}
	btc.Unlock()
	w.asked, sent = 0, 1000+60*rate
	look := func(what string, bytes int64, asked int, again bool) {
		t.Helper()
		tr.last, sent, w.asked = time.Now().Add(-2*time.Second), sent+bytes, 0
		if lookAtTrials(); w.asked != asked || trialAfter.Load() != again {
			t.Errorf("%s: asked %d times, looks again: %v", what, w.asked, trialAfter.Load())
		}
	}
	if lookAtTrials(); w.asked != 0 || !trialAfter.Load() {
		t.Errorf("asked %d times, looks again: %v", w.asked, trialAfter.Load())
	}
	look("it plays on", 2*rate, 0, false)
	look("no event", 0, 0, false)
	// a pause: the output sends silence until it is suspended
	trialWake.Store(true)
	look("paused", 2*rate, 0, true)
	look("silence is sent", 2*rate, 0, false)
	trialWake.Store(true)
	look("suspended", rate, 0, true)
	w.group = ""
	look("nothing is sent any more", 0, 1, false)
	if tr.rest.IsZero() {
		t.Error("the pause was missed")
	}
}

// The streams are not told in the pause: it is tried again without an event.
func TestNoStreamsInThePause(t *testing.T) {
	for _, from := range []int{1, 2} { // the first question, or the one in the switch
		w := newPauseWorld(t)
		w.pause()
		n := 0
		usePactl(t, func(a ...string) (string, error) {
			if strings.Join(a, " ") == "list sink-inputs" {
				if n++; n >= from {
					return "", errors.New("no answer")
				}
			}
			return w.pactl(a...)
		})
		var in time.Duration
		checkLater = func(d time.Duration) *time.Timer { in = d; return time.NewTimer(time.Hour) }
		w.quiet(btPause)
		w.want("no answer", "sbc_xq_453")
		if in < btRetry {
			t.Errorf("question %d: looks again in %v", from, in)
		}
		usePactl(t, w.pactl)
		w.quiet(btRetry)
		w.want("then", "", "sbc_xq_453")
	}
}

func TestNoIdleSwitchWhileMusicPlaysElsewhere(t *testing.T) {
	f := newFakeAudio()
	f.where = map[string]string{"20": "7"}
	o := (&fakePlayers{}).ops(f)
	o.idle = true
	o.pactl = func(a ...string) (string, error) {
		out, err := f.pactl(a...)
		if strings.Join(a, " ") == "list sink-inputs" {
			out += "Sink Input #23\n\tOwner Module: 3\n\tSink: 0\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
		}
		return out, err
	}
	if err := keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { t.Error("switched"); return nil }); err != errPlays {
		t.Error(err)
	}
}

func TestConnectionSignal(t *testing.T) {
	s := &dbus.Signal{Path: "/org/bluez/hci0/dev_02_00_00_00_00_01", Name: "org.freedesktop.DBus.Properties.PropertiesChanged",
		Body: []any{"org.bluez.Device1", map[string]dbus.Variant{"Connected": dbus.MakeVariant(true)}, []string{}}}
	if a, on, ok := connection(s); a != "02:00:00:00:00:01" || !on || !ok {
		t.Errorf("%q %v %v", a, on, ok)
	}
	s.Body[1] = map[string]dbus.Variant{"RSSI": dbus.MakeVariant(int16(-40))}
	if _, _, ok := connection(s); ok {
		t.Error("says nothing about it")
	}
	if _, _, ok := connection(nil); ok {
		t.Error("nil")
	}
}

// Songs that begin while the output is away: the policy sent them to the
// device, but the phone's output got them. On another device they stay.
func TestASongThatStartsInASwitch(t *testing.T) {
	for _, c := range []struct {
		on           string
		music, moved bool
	}{{"0", true, true}, {"50", true, false}, {"17", true, false}, {"0", false, false}} {
		for _, before := range []string{"nothing", "the equalizer", "a song"} {
			f := newFakeAudio()
			switch before {
			case "nothing":
				f.where = map[string]string{}
			case "the equalizer":
				f.where = map[string]string{"20": "7"}
			}
			o := (&fakePlayers{}).ops(f)
			o.music = c.music
			began := false
			o.pactl = func(a ...string) (string, error) {
				out, err := f.pactl(a...)
				switch s := strings.Join(a, " "); {
				case s == "list sinks":
					out += "Sink #50\n\tName: bluez_sink.00_00_00_00_00_02.a2dp_sink\n\tOwner Module: 60\n"
				case s == "list sink-inputs" && began:
					out += "Sink Input #30\n\tOwner Module: 3\n\tSink: " + c.on + "\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
				}
				return out, err
			}
			_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btIdx, began = "17", true; return nil })
			if got := slices.Contains(f.log, "move 30 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink"); got != c.moved {
				t.Errorf("%s was there, a song on sink %s, music %v: %v", before, c.on, c.music, f.log)
			}
		}
	}
}

// The sound service ends in the switch with nothing on the device: the call
// fails at once, and for a moment it looks as before.
func TestAnEndIsWaitedFor(t *testing.T) {
	defer func(old time.Duration) { soundBack = old }(soundBack)
	soundBack = 500 * time.Millisecond
	defer func(old func() bool) { soundAlive = old }(soundAlive)
	for _, c := range []struct{ back, hangs bool }{{true, false}, {false, false}, {false, true}} {
		back := c.back
		soundAlive = func() bool { return c.hangs }
		w := newPauseWorld(t)
		saveBtDevice(pauseAddr, func(d *btDevice) { d.Proven = nil })
		dead := false
		usePactl(t, func(a ...string) (string, error) {
			s := strings.Join(a, " ")
			w.Lock()
			gone := dead
			w.Unlock()
			switch {
			case gone:
				return "", errors.New("connection refused")
			case s == "list sink-inputs":
				return "", nil
			case strings.Contains(s, "switch-codec"):
				w.Lock()
				dead = true
				w.sent++
				w.Unlock()
				if back {
					time.AfterFunc(200*time.Millisecond, func() { w.Lock(); defer w.Unlock(); dead, w.run = false, "another" })
				}
				return "", errors.New("exit status 1")
			}
			return w.pactl(a...)
		})
		w.pause()
		w.quiet(time.Minute)
		if r := btDeviceRecord(pauseAddr); w.sent != 1 || (len(r.Failed) > 0) != c.hangs || r.Trial != "" {
			t.Errorf("%+v: sent %d, %+v", c, w.sent, r)
		}
	}
}

func TestSameRun(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"10:00 +0000 UTC :1.7", "10:00 +0000 UTC :1.7", true},
		{"10:00 +0000 UTC :1.7", "10:00 +0000 UTC :1.9", false},
		{"10:00 +0000 UTC :1.7", "10:00 +0000 UTC none", false},
		{"10:00 +0000 UTC :1.7", "10:00 +0000 UTC ?", true},
		{"10:00 +0000 UTC :1.7", "11:00 +0000 UTC ?", false},
	} {
		if sameRun(c.a, c.b) != c.same || sameRun(c.b, c.a) != c.same {
			t.Errorf("%q, %q", c.a, c.b)
		}
	}
}

// A stream that changed is not known yet, and a recording settles it unseen:
// the wish is looked at again all the same.
func TestAWishIsNotForgotten(t *testing.T) {
	w := newPauseWorld(t)
	looks.sleep = func(time.Time) (sleepState, bool) { return soundPlays, true }
	defer func() { looks.sleep = func(time.Time) (sleepState, bool) { return sleepUnknown, false } }()
	inputs()
	w.quiet(time.Hour)
	w.pause()
	var in time.Duration
	checkLater = func(d time.Duration) *time.Timer { in = d; return time.NewTimer(time.Hour) }
	w.quiet(btPause)
	if !looks.waits() || in < btPause || in > 2*btRetry {
		t.Errorf("waits %v, looked at again in %v", looks.waits(), in)
	}
}

func TestAfterACall(t *testing.T) {
	w := newPauseWorld(t)
	w.pause()
	inner := *fakePactl.Load()
	usePactl(t, func(a ...string) (string, error) {
		if strings.Join(a, " ") == "list sink-inputs" {
			return "Sink Input #9\n\tSink: 1\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"call\"\n", nil
		}
		return inner(a...)
	})
	var in time.Duration
	checkLater = func(d time.Duration) *time.Timer { in = d; return time.NewTimer(time.Hour) }
	w.quiet(time.Hour)
	if w.sent != 0 || in < callLater || in > 2*callLater {
		t.Errorf("sent %d, looked at again in %v", w.sent, in)
	}
}

func TestLimitedRightBeforeTheSwitch(t *testing.T) {
	w := newPauseWorld(t)
	lookup := bluez.(stubBluez)
	n := 0
	bluez = stubBluez{func() btDeviceInfo {
		if n++; n > 1 {
			limited.Store(true)
		}
		return lookup.info()
	}}
	defer limited.Store(false)
	w.pause()
	if w.quiet(time.Hour); w.sent != 0 || n < 2 {
		t.Errorf("sent %d, looked %d times", w.sent, n)
	}
}

// A sound service that hangs in the switch holds the routing up only so long:
// every question gets the time that is left.
func TestASwitchEndsInTime(t *testing.T) {
	var given []time.Duration
	ask := until(time.Now().Add(300*time.Millisecond), func(d time.Duration, _ ...string) (string, error) {
		given = append(given, d)
		time.Sleep(min(d, 200*time.Millisecond))
		return "", errors.New("killed")
	})
	began := time.Now()
	for range 20 {
		_, _ = ask("list")
	}
	if d := time.Since(began); d > time.Second || len(given) < 2 || len(given) > 4 || given[1] > 150*time.Millisecond {
		t.Errorf("%v, %v", d, given)
	}
	if _, err := ask("list"); !errors.Is(err, errLate) {
		t.Error(err)
	}
}

// A level that has just failed may have frozen the device: nothing is sent to
// it in this connection, also not when the sound service or this one was
// started again since.
func TestNothingIsSentAfterAFailure(t *testing.T) {
	for _, since := range []string{"nothing", "the sound service", "this one"} {
		w := newPauseWorld(t)
		wantLevel(pauseAddr, "")
		saveBtDevice(pauseAddr, func(d *btDevice) { *d = btDevice{Codec: "sbc_xq_453", Told: true} })
		w.Lock()
		w.have = "sbc_xq_453" // the choice, tried out at every connection
		w.Unlock()
		liveBluez.connected(pauseAddr, true, time.Now().Add(-time.Hour))
		w.quiet(time.Second)
		btc.Lock()
		if btc.trials[pauseCard] == nil {
			t.Fatal("no trial")
		}
		levelFailed(pauseCard, pauseAddr, "x", "sbc_xq_453", soundRunID(), "test")
		btc.Unlock()
		w.pause()
		switch since {
		case "the sound service": // for a moment there is no card
			usePactl(t, func(a ...string) (string, error) {
				if strings.Join(a, " ") == "list cards" {
					return "", nil
				}
				return w.pactl(a...)
			})
			looks.changed(true)
			checkBtCodec()
			usePactl(t, w.pactl)
			looks.changed(true)
		case "this one":
			btc.Lock()
			btc.stepped = nil
			btc.Unlock()
			liveBluez.connected(pauseAddr, false, time.Now()) // it has not seen the beginning
		}
		old := func() {
			btc.Lock()
			btc.seen = map[string]time.Time{pauseCard: time.Now().Add(-time.Hour)}
			btc.Unlock()
		}
		old()
		w.quiet(time.Hour)
		if w.quiet(time.Hour); w.sent != 0 {
			t.Errorf("sent %d after a start of %s", w.sent, since)
		}
		// the next connection, a minute old
		btc.Lock()
		if btc.stepped != nil {
			btc.stepped[pauseAddr] = time.Now().Add(-time.Hour)
		}
		btc.Unlock()
		liveBluez.connected(pauseAddr, true, time.Now().Add(-autoCalm))
		old()
		if w.quiet(time.Hour); w.sent != 1 {
			t.Errorf("next connection after %s: sent %d", since, w.sent)
		}
	}
}
