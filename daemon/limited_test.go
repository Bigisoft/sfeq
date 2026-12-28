package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sfeq/internal/eqroute"
)

// limitedPhone is a sound service the module was not made for, with a Bluetooth
// device. ruleRead: it has started after the rule for where music starts was
// written. touched is what was asked about streams although it must not be.
func limitedPhone(t *testing.T, ruleRead bool) (p *phoneSound, touched *[]string) {
	t.Helper()
	useTempSettings(t, settings{Enabled: true, Preset: "flat"})
	d := t.TempDir()
	t.Setenv("PULSE_RUNTIME_PATH", d)
	pid := filepath.Join(d, "pid")
	if err := os.WriteFile(pid, []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	oldPaths, oldBad, oldRead := routePaths, routeBad, policyRead
	oldOn, oldWant, oldArgs, oldBlue := helperOn, routeWant, startArgs, bluez
	routePaths = eqroute.Paths{File: filepath.Join(d, "route.conf")}
	routeBad, policyRead, helperOn = filepath.Join(d, "failed"), func() bool { return true }, func() bool { return true }
	bluez = stubBluez{func() btDeviceInfo { return btDeviceInfo{adapter: -1, transport: "idle"} }}
	if ruleRead {
		if err := os.WriteFile(routePaths.File, []byte("rule"), 0600); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(time.Minute)
		if err := os.Chtimes(pid, later, later); err != nil {
			t.Fatal(err)
		}
	}
	p = atStart(ruleRead)
	p.sinks += sinkText(7, "bluez_sink.00_11_22_AA_BB_CC.a2dp_sink", "8", "")
	p.use(t)
	touched = new([]string)
	inner := *fakePactl.Load()
	usePactl(t, func(a ...string) (string, error) {
		if touchesStreams(a) {
			if err := musicHasOutput(); err != nil {
				return "", err
			}
			*touched = append(*touched, strings.Join(a, " "))
		}
		return inner(a...)
	})
	limited.Store(true)
	t.Cleanup(func() {
		limited.Store(false)
		oldPlugin.Store(false)
		routeAgain.Store(false)
		routePaths, routeBad, policyRead = oldPaths, oldBad, oldRead
		helperOn, routeWant, startArgs, bluez = oldOn, oldWant, oldArgs, oldBlue
	})
	return p, touched
}

// In a sound service the module does not fit, whatever this one does, no stream
// is listed, moved or set, and nothing is loaded that music would have to be
// moved to. The route has an output here: that is not enough.
func TestNoStreamIsTouchedWithoutTheModule(t *testing.T) {
	p, touched := limitedPhone(t, false)
	btc.Lock()
	btc.seen = map[string]time.Time{"bluez_card.00_11_22_AA_BB_CC": time.Now().Add(-time.Hour)}
	btc.Unlock()
	watchLost()
	displaced["6"] = ""
	defer clear(displaced)
	switched := false
	for name, f := range map[string]func(){
		"ensureSink": ensureSink, "route": route, "checkOutput": checkOutput, "checkCallMusic": checkCallMusic, "askRoute": askRoute,
		"watchdog": watchdog, "checkLost": checkLost, "releaseStreams": releaseStreams, "findStalled": findStalled, "mendRoute": mendRoute,
		"followSound": followSound, "checkBtCodec": checkBtCodec, "checkAppMic": checkAppMic,
		"clearStandin": func() { clearStandin(lookingParkOps(), false) },
		"State":        func() { _, _ = (api{}).State() },
		"restart": func() {
			restartRefusal(restartOps{pactl: pactl, callState: func() (string, error) { return "none", nil }, bluetooth: func() (string, error) { return "", nil }})
		},
		"a tap": func() { switched = (api{}).SetBtDeviceCodec(soundcore, "sbc") == nil },
	} {
		looks.changed(true)
		f()
		if len(*touched)+len(p.loads)+len(p.moves) > 0 {
			t.Fatalf("%s: asked %q, loaded %q, moved %q", name, *touched, p.loads, p.moves)
		}
	}
	if switched {
		t.Error("the quality can be changed")
	}
}

// The rule for where music starts does not need the streams, but the policy rule
// must have been read.
func TestTheRuleWithoutTheStreams(t *testing.T) {
	limitedPhone(t, false)
	hdAskDirOld := hdAskDir
	hdAskDir = t.TempDir()
	defer func() { hdAskDir = hdAskDirOld }()
	routeWant = func() (string, eqroute.Match, error) {
		return "rule", eqroute.Match{Prop: "droid.output.media", Method: "equals", Arg: "true"}, nil
	}
	startArgs = func() []string { return []string{"module-ladspa-sink", "sink_master=sink.out"} }
	read := false
	policyRead = func() bool { return read }
	askRoute()
	if l, _ := os.ReadDir(hdAskDir); len(l) != 0 || routeAgain.Load() {
		t.Errorf("asked for: %v", l)
	}
	read = true
	done := make(chan bool)
	go func() {
		for range 300 {
			if l, _ := os.ReadDir(hdAskDir); len(l) > 0 {
				_ = os.WriteFile(routePaths.File, []byte("rule"), 0600)
				done <- true
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		done <- false
	}()
	askRoute()
	if !<-done {
		t.Error("not asked for")
	}
}

func TestWhatIsLeftWithoutTheModule(t *testing.T) {
	limitedPhone(t, false)
	if used, known := ruleUsed(soundServiceStart()); used || !known || limitedTo(placedUnseen()) != "nothing" {
		t.Error("no rule is read")
	}
	limitedPhone(t, true)
	if used, known := ruleUsed(soundServiceStart()); !used || !known || limitedTo(placedUnseen()) != "phone" {
		t.Error("the rule is read")
	}
	limited.Store(false)
	if placedUnseen() || limitedTo(true) != "" {
		t.Error("with the module it is looked at")
	}
}

func TestLimitedAsLongAsTheModuleIsMissing(t *testing.T) {
	p, _ := limitedPhone(t, false)
	defer func(old string) { guardPath = old }(guardPath)
	guardPath = filepath.Join(t.TempDir(), "guard.json")
	limited.Store(false)
	guardNow(true) // there is no module for it to load
	if !limited.Load() {
		t.Error("it is not there")
	}
	p.modules += "Module #20\n\tName: " + guardModule + "\n\tArgument: rev=ab\n"
	looks.changed(true)
	if err := musicHasOutput(); err != nil {
		t.Error(err)
	}
	if guardNow(true); limited.Load() {
		t.Error("it is there")
	}
	// unloaded by hand: the next question about the streams tells
	guardAgain.Store(false)
	p.modules = moduleText(9, "module-policy-enforcement")
	looks.changed(true)
	told := make(chan bool, 9)
	defer serving.Store(false)
	defer func(old func()) { checkGuard = old }(checkGuard)
	checkGuard = func() { told <- true }
	for _, ours := range []bool{false, true} { // not from sfeq --diag
		if serving.Store(ours); musicHasOutput() == nil {
			t.Error("streams without the module")
		}
		if time.Sleep(20 * time.Millisecond); !ours && len(told) > 0 {
			t.Error("another program loads it")
		}
	}
	select {
	case <-told:
	case <-time.After(3 * time.Second):
		t.Error("nobody looks")
	}
}

// The sound service ended in an app call, and the new one has no module: nobody
// can tell when the call ends, so it does not count any more.
func TestAnAppCallEndsWithTheModule(t *testing.T) {
	limitedPhone(t, false)
	limited.Store(false)
	inner := *fakePactl.Load()
	var sent []string
	usePactl(t, func(a ...string) (string, error) {
		if a[0] == "list" && a[1] == "cards" {
			return "Card #1\n\tName: bluez_card.00_11_22_AA_BB_CC\n\tProfiles:\n\t\ta2dp_sink: x\n\t\thandsfree_head_unit: x\n\tActive Profile: a2dp_sink\n", nil
		}
		if a[0] == "set-card-profile" {
			sent = append(sent, strings.Join(a, " "))
		}
		return inner(a...)
	})
	mu.Lock()
	cur.AppCallMic = "headset"
	mu.Unlock()
	appCall.Store(true)
	defer func() { appCall.Store(false); appMicNow = appMic{} }()
	setLimited(true)
	checkCallMusic() // with what is known from before
	looks.changed(true)
	checkCallMusic()
	if checkAppMic(); appCall.Load() || len(sent) > 0 {
		t.Errorf("call %v, sent %q", appCall.Load(), sent)
	}
	appCall.Store(true)
	if checkAppMic(); len(sent) > 0 {
		t.Errorf("sent %q", sent)
	}
}
