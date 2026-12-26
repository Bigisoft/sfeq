package main

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type stubBluez struct{ info func() btDeviceInfo }

func (s stubBluez) lookup(string) (btDeviceInfo, error) { return s.info(), nil }

// pauseWorld is a device at Standard for which High is chosen and proven.
type pauseWorld struct {
	sync.Mutex
	t         *testing.T
	have      string
	transport string
	group     string // of the stream that plays, "": it is paused
	starts    bool   // it goes on in the last moment before a switch
	refuse    bool
	at        time.Time
	switches  []string
	asked     int // for the streams
	suspended []string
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
		return btDeviceInfo{Name: "Test Buds", Alias: "Test Buds", adapter: -1, caps: []sbcInfo{s}, transport: w.transport}
	}}
	looks.reset(func() time.Time { w.Lock(); defer w.Unlock(); return w.at })
	w.event("Event 'new' on card #1")
	btc.Lock()
	btc.seen = map[string]time.Time{pauseCard: time.Now().Add(-time.Minute)}
	btc.auto, btc.autoRuns, btc.corrected, btc.switched, btc.trials, btc.judged = nil, nil, nil, nil, nil, nil
	btc.Unlock()
	saveBtDevice(pauseAddr, func(d *btDevice) { *d = btDevice{Codec: "sbc_xq_453", Proven: []string{"sbc_xq_453"}, Told: true} })
	t.Cleanup(func() {
		bluez, checkLater = old, oldLater
		looks.reset(time.Now)
		levelWaits.Store(false)
		levelTimer.Lock()
		if levelTimer.t != nil {
			levelTimer.t.Stop()
		}
		levelTimer.Unlock()
		stopRecover(pauseAddr)
		liveBluez.connected(pauseAddr, false, time.Now())
		btc.Lock()
		btc.seen, btc.auto, btc.autoRuns, btc.corrected, btc.switched, btc.trials, btc.judged = nil, nil, nil, nil, nil, nil, nil
		btc.Unlock()
		trialActive.Store(false)
		wantLevel(pauseAddr, "", time.Now())
		mu.Lock()
		delete(cur.BtDevices, pauseAddr)
		mu.Unlock()
		btLive.Lock()
		btLive.st = nil
		btLive.Unlock()
	})
	return w
}

func (w *pauseWorld) pactl(a ...string) (string, error) {
	w.Lock()
	defer w.Unlock()
	switch s := strings.Join(a, " "); {
	case s == "list cards":
		return "Card #1\n\tName: " + pauseCard + "\n\tProfiles:\n\t\ta2dp_sink: x\n\tActive Profile: a2dp_sink\n", nil
	case s == "list sinks":
		return strings.Replace(btRouteSinks, "PROFILE", "a2dp_sink", 1) + "Sink #9\n\tName: " + standinSink + "\n\tOwner Module: 42\n", nil
	case s == "list sink-inputs":
		w.asked++
		corked, group := "no", w.group
		if w.asked > 1 && w.starts {
			group = "player"
		}
		if group == "" {
			corked, group = "yes", "player"
		}
		return "Sink Input #6\n\tSink: 4\n\tCorked: " + corked + "\n\tProperties:\n\t\tpolicy.group = \"" + group + "\"\n", nil
	case s == "list modules":
		return "\t\tpolicy.sink_route.target = \"bta2dp\"\n", nil
	case strings.Contains(s, "switch-codec"):
		if w.refuse {
			return "", errors.New("refused")
		}
		w.have = strings.Trim(a[len(a)-1], `"`)
		w.switches = append(w.switches, w.have)
	case strings.HasSuffix(s, "get-codec"):
		return `"` + w.have + "\"\n", nil
	case a[0] == "suspend-sink":
		w.suspended = append(w.suspended, a[2])
	}
	return "", nil
}

func (w *pauseWorld) event(l string) { looks.event(l) }

// quiet lets so much time pass, and looks as the timer would.
func (w *pauseWorld) quiet(d time.Duration) {
	w.Lock()
	w.at = w.at.Add(d)
	w.asked = 0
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
	if st := currentBtDevice(); len(switches) == 0 && (st == nil || st.Later != later) {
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

func TestUpWaitsForAPause(t *testing.T) {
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
	if !slices.Equal(w.suspended, []string{"1", "0"}) {
		t.Errorf("the stand-in: %v", w.suspended)
	}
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

func TestUpNotRightAfterConnecting(t *testing.T) {
	w := newPauseWorld(t)
	w.pause()
	liveBluez.connected(pauseAddr, true, time.Now().Add(-btCalm/2))
	w.quiet(time.Minute)
	w.want("just connected", "sbc_xq_453")
	liveBluez.connected(pauseAddr, true, time.Now().Add(-btCalm))
	w.quiet(time.Second)
	w.want("connected for long enough", "", "sbc_xq_453")
}

func TestUpNotWhileTheChannelIsBusy(t *testing.T) {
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
	if btc.auto[pauseCard] || !btc.autoRuns[pauseAddr].at.IsZero() {
		t.Error("counted as a switch")
	}
	w.Lock()
	w.starts = false
	w.Unlock()
	w.pause()
	w.quiet(btPause)
	w.want("the next pause", "", "sbc_xq_453")
}

func TestATapDuringTheWait(t *testing.T) {
	w := newPauseWorld(t)
	w.quiet(time.Hour)
	w.want("it plays", "sbc_xq_453")
	wantLevel(pauseAddr, "sbc_xq_453", time.Now())
	liveBluez.connected(pauseAddr, true, time.Now().Add(-btCalm/2))
	w.quiet(time.Second)
	if w.switches != nil {
		t.Error("just connected: not yet")
	}
	liveBluez.connected(pauseAddr, true, time.Now().Add(-btCalm))
	w.Lock()
	w.transport = "pending"
	w.Unlock()
	w.quiet(time.Second)
	if w.switches != nil {
		t.Error("the channel is just being started: not yet")
	}
	w.Lock()
	w.transport = "active"
	w.Unlock()
	w.quiet(time.Second)
	w.want("at once, also while it plays", "", "sbc_xq_453")
	if w.suspended != nil {
		t.Error("music that plays is not held up")
	}
}

func TestDownIsNotHeldUp(t *testing.T) {
	w := newPauseWorld(t)
	w.Lock()
	w.have = "sbc_xq_552"
	w.Unlock()
	saveBtDevice(pauseAddr, func(d *btDevice) { d.Failed = []string{"sbc_xq_552"} })
	liveBluez.connected(pauseAddr, true, time.Now())
	w.quiet(0)
	w.want("a level that failed", "", "sbc_xq_453")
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

func TestLaterIsNotAnotherConnection(t *testing.T) {
	b := btDeviceState{CodecNow: "sbc", Later: "sbc_xq_453"}
	if b.show("sbc_xq_453", ""); b.Level != "sbc" || b.Later != "sbc_xq_453" || b.Reason != "" {
		t.Errorf("%+v", b)
	}
	if b.show("sbc_xq_453", "sbc_xq_453"); b.Level != "sbc_xq_453" || b.Later != "" {
		t.Errorf("tapped: %+v", b)
	}
}

// A song that begins while the output is away.
func TestANewSongDuringASwitchIsParked(t *testing.T) {
	f := newFakeAudio()
	pl := &fakePlayers{playing: []string{"p"}}
	o := pl.ops(f)
	n, looked := uint64(0), 0
	o.born = func() uint64 { return n }
	o.pactl = func(a ...string) (string, error) {
		out, err := f.pactl(a...)
		s := strings.Join(a, " ")
		if s == "list sinks" && n == 1 {
			if looked++; looked == 2 {
				f.btGone, f.btIdx = false, "17"
			}
		}
		if s == "list sink-inputs" && n == 1 && f.where["30"] != "" {
			out += "Sink Input #30\n\tOwner Module: 3\n\tSink: " + f.where["30"] + "\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
		}
		return out, err
	}
	o.timeout = time.Second
	_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error {
		f.btGone, f.btIdx, f.where["30"] = true, "x", "0"
		n++
		return nil
	})
	i := slices.Index(f.log, "move 30 "+standinSink)
	j := slices.Index(f.log, "move 30 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink")
	if i < 0 || j < i || len(pl.log) > 0 {
		t.Errorf("%v, players %v", f.log, pl.log)
	}
}

func TestPausedPlayersAreHandedOn(t *testing.T) {
	f := newFakeAudio()
	pl := &fakePlayers{playing: []string{"p"}}
	o := pl.ops(f)
	var got []string
	o.paused = func(p []string) { got = p }
	_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btGone, f.btIdx = true, "x"; return nil })
	if !slices.Equal(got, []string{"p"}) {
		t.Errorf("%v", got)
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

// Nothing has a stream when the switch begins, and then a song starts.
func TestASongStartsInAnEmptySwitch(t *testing.T) {
	f := newFakeAudio()
	f.where = map[string]string{}
	o := (&fakePlayers{}).ops(f)
	n := uint64(0)
	o.idle, o.born, o.timeout = true, func() uint64 { return n }, time.Second
	o.pactl = func(a ...string) (string, error) {
		out, err := f.pactl(a...)
		if n == 1 && strings.Join(a, " ") == "list sink-inputs" {
			f.btGone, f.btIdx = false, "17"
			out += "Sink Input #30\n\tOwner Module: 3\n\tSink: 0\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
		}
		return out, err
	}
	_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btGone, f.btIdx = true, "x"; n++; return nil })
	i := slices.Index(f.log, "move 30 "+standinSink)
	j := slices.Index(f.log, "move 30 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink")
	if i < 0 || j < i {
		t.Errorf("%v", f.log)
	}
}

// The song starts in the moment the output is back; or on another device.
func TestTheLastSongOfASwitch(t *testing.T) {
	for on, moved := range map[string]bool{"0": true, "50": false, "17": false} {
		f := newFakeAudio()
		f.where = map[string]string{}
		o := (&fakePlayers{}).ops(f)
		n := uint64(0)
		o.born, o.timeout = func() uint64 { return n }, time.Second
		o.pactl = func(a ...string) (string, error) {
			out, err := f.pactl(a...)
			switch s := strings.Join(a, " "); {
			case s == "list sinks":
				out += "Sink #50\n\tName: bluez_sink.00_00_00_00_00_02.a2dp_sink\n\tOwner Module: 60\n"
			case s == "list sink-inputs" && n == 1:
				out += "Sink Input #30\n\tOwner Module: 3\n\tSink: " + on + "\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
			}
			return out, err
		}
		_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btIdx = "17"; n++; return nil })
		if got := slices.Contains(f.log, "move 30 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink"); got != moved {
			t.Errorf("a song on sink %s: %v", on, f.log)
		}
	}
}

// Seen in PulseAudio: a player that starts on the suspended stand-in lets the
// equalizer run while its own stream stays paused.
func TestAnEqualizerThatStandsStillAfterASwitch(t *testing.T) {
	for _, plays := range []bool{true, false} {
		f := newFakeAudio()
		f.where = map[string]string{"20": "7", "22": "8"}
		f.corked = "22"
		o := (&fakePlayers{}).ops(f)
		var did []string
		o.idle, o.timeout = true, time.Second
		o.pactl = func(a ...string) (string, error) {
			if a[0] == "suspend-sink" {
				did = append(did, a[1]+" "+a[2])
				return "", nil
			}
			return f.pactl(a...)
		}
		_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error {
			if f.btIdx = "17"; plays { // now the player runs, and the equalizer's stream does not
				f.corked = "20"
			}
			return nil
		})
		want := []string{standinSink + " 1", standinSink + " 0"}
		if plays {
			eq := "sink.sfeq_bt_AA_BB_CC_DD_EE_FF"
			want = []string{standinSink + " 1", eq + " 1", eq + " 0", standinSink + " 0"}
		}
		if !slices.Equal(did, want) {
			t.Errorf("plays %v: %v, want %v", plays, did, want)
		}
	}
}

// The stand-in stays loaded: waking it in every sweep would be a change each
// time, and the regular look would never end.
func TestTheStandinIsWokenOnce(t *testing.T) {
	asleep := standinAsleep.Load()
	defer standinAsleep.Store(asleep)
	standinAsleep.Store(true)
	f := newFakeAudio()
	f.standin, f.standinOf = true, "42"
	o := (&fakePlayers{}).ops(f)
	fail, woken := true, 0
	o.pactl = func(a ...string) (string, error) {
		if a[0] == "suspend-sink" {
			if woken++; fail {
				return "", errors.New("it hangs")
			}
			return "", nil
		}
		return f.pactl(a...)
	}
	clearStandin(o, false)
	fail = false
	for range 5 {
		clearStandin(o, false)
	}
	if woken != 2 {
		t.Errorf("%d times", woken)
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

func TestATapWhilePendingForLong(t *testing.T) {
	w := newPauseWorld(t)
	set := func(s string) { w.Lock(); w.transport = s; w.Unlock() }
	set("pending")
	defer func() { pendingSince.m = nil }()
	wantLevel(pauseAddr, "sbc_xq_453", time.Now())
	w.quiet(0)
	if w.switches != nil {
		t.Error("at once")
	}
	older := func() {
		p := pendingSince.m[pauseAddr]
		p.first = p.first.Add(-pendingFor)
		pendingSince.m[pauseAddr] = p
	}
	older()
	set("active")
	w.quiet(0) // it started, and the choice is carried out
	w.want("it started", "", "sbc_xq_453")
	w.Lock()
	w.have, w.switches = "sbc", nil
	w.Unlock()
	set("pending")
	btc.Lock()
	btc.auto, btc.switched = map[string]bool{}, map[string]string{}
	btc.seen = map[string]time.Time{pauseCard: time.Now().Add(-time.Minute)}
	btc.Unlock()
	wantLevel(pauseAddr, "sbc_xq_453", time.Now())
	w.quiet(0)
	if w.switches != nil {
		t.Error("another start counts from its beginning")
	}
	older()
	w.quiet(0)
	w.want("it stays pending", "", "sbc_xq_453")
}

// A choice is not lost when the sound service does not answer just then.
func TestATapWithoutAnAnswer(t *testing.T) {
	w := newPauseWorld(t)
	for _, what := range []string{"get-codec", "cards"} {
		btc.Lock()
		btc.again = time.Time{}
		btc.Unlock()
		wantLevel(pauseAddr, "sbc_xq_453", time.Now())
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
	tr := newTrial(pauseAddr, "x", "sbc_xq_453", true, now)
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
	beginTrial(pauseCard, pauseAddr, "x", "sbc_xq_453", 0, false, false)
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

func TestWhenHeldMusicGoesOn(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	here := heldView{here: true}
	for name, c := range map[string]struct {
		looks []heldView // at 1, 4, 7 ... s
		want  heldAct
	}{
		"back on the device":           {[]heldView{{}, here, here}, heldPlay},
		"not at once":                  {[]heldView{{}, here}, heldWait},
		"it went again":                {[]heldView{here, {}, here}, heldWait},
		"on the speaker":               {[]heldView{{}, {}, {}, {}}, heldWait},
		"a call":                       {[]heldView{here, {here: true, call: true}}, heldWait},
		"something plays":              {[]heldView{here, {here: true, playing: true}}, heldDrop},
		"the user disconnected it":     {[]heldView{{drop: btDrop{dropLocal, at(3)}}}, heldDrop},
		"put in the case":              {[]heldView{{drop: btDrop{"org.bluez.Reason.Remote", at(3)}}}, heldDrop},
		"put away during the switch":   {[]heldView{{drop: btDrop{"org.bluez.Reason.Remote", at(-4)}}}, heldDrop},
		"it hung and connected again":  {[]heldView{{drop: btDrop{dropTimeout, at(3)}}, {here: true, drop: btDrop{dropTimeout, at(3)}}, {here: true, drop: btDrop{dropTimeout, at(3)}}}, heldPlay},
		"the service disconnected it":  {[]heldView{{here: true, ours: at(2), drop: btDrop{dropLocal, at(3)}}, {here: true, ours: at(2), drop: btDrop{dropLocal, at(3)}}}, heldPlay},
		"an old end of the connection": {[]heldView{{here: true, drop: btDrop{dropLocal, at(-9)}}, {here: true, drop: btDrop{dropLocal, at(-9)}}}, heldPlay},
		"it took too long":             {append(make([]heldView, 50), here), heldDrop},
	} {
		h, act := &heldMusic{at: t0, from: at(-6)}, heldWait
		for i, v := range c.looks {
			if act, _ = h.next(v, at(1+3*i)); act != heldWait {
				break
			}
		}
		if act != c.want {
			t.Errorf("%s: %v, want %v", name, act, c.want)
		}
	}
}

func TestHeldHere(t *testing.T) {
	sk := parseSinks(strings.Replace(btRouteSinks, "PROFILE", "a2dp_sink", 1))
	in := func(sink, group string) []input {
		return []input{{id: "6", sink: sink, corked: true, props: map[string]string{"policy.group": group}}}
	}
	for name, c := range map[string]struct {
		sk     []sinkInfo
		ins    []input
		target string
		want   bool
	}{
		"there":                   {sk, in("4", "player"), "bta2dp", true},
		"left on the speaker":     {sk, in("3", "player"), "bta2dp", false},
		"music goes elsewhere":    {sk, in("4", "player"), "ihf", false},
		"no output":               {sk[:2], nil, "bta2dp", false},
		"an alarm on the speaker": {sk, in("1", "alarm"), "bta2dp", true},
		"music of an Android app": {sk, in("4", "player"), "bta2dpforalien", true},
	} {
		if got := heldHere(pauseAddr, c.sk, c.ins, c.target); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestTheUserTakesOver(t *testing.T) {
	sig := func(k, v string) *dbus.Signal {
		return &dbus.Signal{Name: "org.freedesktop.DBus.Properties.PropertiesChanged", Body: []any{"org.mpris.MediaPlayer2.Player", map[string]dbus.Variant{k: dbus.MakeVariant(v)}, []string{}}}
	}
	for s, want := range map[*dbus.Signal]bool{sig("PlaybackStatus", "Playing"): true, sig("PlaybackStatus", "Stopped"): true, sig("PlaybackStatus", "Paused"): false, sig("Metadata", "Playing"): false, nil: false} {
		if tookOver(s) != want {
			t.Errorf("%v", s)
		}
	}
	old := watchPlayers
	defer func() { watchPlayers = old }()
	stopped := 0
	can := false
	watchPlayers = func(func()) (func(), bool) { return func() { stopped++ }, can }
	holdMusic(pauseAddr, nil)
	if held.m != nil {
		t.Error("nothing was paused")
	}
	if holdMusic(pauseAddr, []string{"a"}); held.m != nil {
		t.Error("what the user does is not seen")
	}
	can = true
	holdMusic(pauseAddr, []string{"a"})
	h := held.m
	holdMusic(pauseAddr, []string{"b"})
	if held.m != h || !slices.Equal(h.players, []string{"a", "b"}) {
		t.Errorf("%+v", held.m)
	}
	userPlayed(&heldMusic{})
	if held.m != h {
		t.Error("that was an older one")
	}
	if userPlayed(h); held.m != nil || stopped != 1 {
		t.Error("it goes on although the user took over")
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
