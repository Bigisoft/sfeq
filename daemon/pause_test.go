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
		bluez = old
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
	f.where = map[string]string{"20": "7", "23": "0"} // the equalizer's own stream, a player on the phone
	pl := &fakePlayers{playing: []string{"p"}}
	_ = keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btGone, f.btIdx = true, "x"; return nil })
	if len(pl.log) != 0 || f.where["23"] != "0" {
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
		"it hung and connected again":  {[]heldView{{drop: btDrop{dropTimeout, at(3)}}, {here: true, drop: btDrop{dropTimeout, at(3)}}, {here: true, drop: btDrop{dropTimeout, at(3)}}}, heldPlay},
		"the service disconnected it":  {[]heldView{{here: true, ours: at(2), drop: btDrop{dropLocal, at(3)}}, {here: true, ours: at(2), drop: btDrop{dropLocal, at(3)}}}, heldPlay},
		"an old end of the connection": {[]heldView{{here: true, drop: btDrop{dropLocal, at(-5)}}, {here: true, drop: btDrop{dropLocal, at(-5)}}}, heldPlay},
		"it took too long":             {append(make([]heldView, 50), here), heldDrop},
	} {
		h, act := &heldMusic{at: t0}, heldWait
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
	watchPlayers = func(func()) func() { return func() { stopped++ } }
	holdMusic(pauseAddr, nil)
	if held.m != nil {
		t.Error("nothing was paused")
	}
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
