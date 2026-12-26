package main

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeRestart struct {
	out        map[string]string
	mce        string
	log        []string
	err        error
	device     string
	connecting string
}

func newFakeRestart() *fakeRestart {
	return &fakeRestart{mce: "none", out: map[string]string{
		"list cards":          "Card #0\n\tName: droid_card.primary\n\tActive Profile: default\nCard #1\n\tName: bluez_card.AA_BB_CC_DD_EE_FF\n\tActive Profile: a2dp_sink\n",
		"list sink-inputs":    "Sink Input #3\n\tSink: 1\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n",
		"list source-outputs": "",
		"list modules":        "\t\tpolicy.sink_route.target = \"bta2dp\"\n",
	}}
}

func (f *fakeRestart) ops() restartOps {
	return restartOps{
		pactl: func(a ...string) (string, error) {
			out, ok := f.out[strings.Join(a, " ")]
			if !ok {
				return "", errors.New("no answer")
			}
			return out, nil
		},
		callState: func() (string, error) {
			if f.mce == "" {
				return "", errors.New("no mce")
			}
			return f.mce, nil
		},
		playing:    func() []string { return []string{"a", "b"} },
		pause:      func(n string) error { f.log = append(f.log, "pause "+n); return nil },
		play:       func(n string) error { f.log = append(f.log, "play "+n); return nil },
		sleep:      func(time.Duration) {},
		start:      func() error { f.log = append(f.log, "start"); return f.err },
		bluetooth:  func() string { return f.device },
		connecting: func() string { return f.connecting },
	}
}

func TestRestartSound(t *testing.T) {
	f := newFakeRestart()
	if no := restartSound(f.ops()); no != "" {
		t.Fatalf("refused: %s", no)
	}
	// the music must not come back on the phone's speaker
	if want := []string{"pause a", "pause b", "start"}; !slices.Equal(f.log, want) {
		t.Errorf("got %v, want %v", f.log, want)
	}
	f = newFakeRestart()
	f.err = errors.New("no such unit")
	if no := restartSound(f.ops()); no == "" {
		t.Error("it did not start: say so")
	}
}

func TestRestartSoundRefused(t *testing.T) {
	for why, c := range map[string]struct {
		change func(*fakeRestart)
		want   string // "" allowed
	}{
		"a phone call":    {func(f *fakeRestart) { f.mce = "active" }, "call"},
		"the phone rings": {func(f *fakeRestart) { f.mce = "ringing" }, "call"},
		"mce gone, call profile": {func(f *fakeRestart) {
			f.mce = ""
			f.set("list cards", "Active Profile: default", "Active Profile: voicecall")
		}, "call"},
		"no mce, call on headphones":    {func(f *fakeRestart) { f.mce = ""; f.set("list cards", "a2dp_sink", "handsfree_head_unit") }, "call"},
		"their call profile, no call":   {func(f *fakeRestart) { f.set("list cards", "a2dp_sink", "handsfree_head_unit") }, ""},
		"an app call":                   {func(f *fakeRestart) { f.set("list sink-inputs", "\"player\"", "\"othercall\"") }, "call"},
		"the policy routes a call":      {func(f *fakeRestart) { f.set("list modules", "bta2dp", "ihfforcall") }, "call"},
		"the policy routes an app call": {func(f *fakeRestart) { f.set("list modules", "bta2dp", "earpieceforalien") }, "call"},
		"music of an Android app":       {func(f *fakeRestart) { f.set("list modules", "bta2dp", "bta2dpforalien") }, ""},
		"a recording":                   {func(f *fakeRestart) { f.out["list source-outputs"] = "Source Output #5\n\tSource: 3\n\tCorked: no\n" }, "recording"},
		"a paused one and a running": {func(f *fakeRestart) {
			f.out["list source-outputs"] = "Source Output #5\n\tCorked: yes\nSource Output #6\n\tCorked: no\n"
		}, "recording"},
		"only a paused one":          {func(f *fakeRestart) { f.out["list source-outputs"] = "Source Output #5\n\tCorked: yes\n" }, ""},
		"no answer about recordings": {func(f *fakeRestart) { delete(f.out, "list source-outputs") }, "answer"},
		"a device is connected":      {func(f *fakeRestart) { f.device = "Test Speaker" }, "Test Speaker is connected"},
		"a device just connects":     {func(f *fakeRestart) { f.connecting = "Test Speaker" }, "Test Speaker is just connecting"},
		"mce gone, all quiet":        {func(f *fakeRestart) { f.mce = "" }, ""},
	} {
		f := newFakeRestart()
		c.change(f)
		no := restartSound(f.ops())
		if (no == "") != (c.want == "") || !strings.Contains(no, c.want) {
			t.Errorf("%s: %q", why, no)
		}
		if no != "" && len(f.log) > 0 {
			t.Errorf("%s: refused, but did %v", why, f.log)
		}
	}
}

func (f *fakeRestart) set(cmd, old, now string) {
	f.out[cmd] = strings.Replace(f.out[cmd], old, now, 1)
}

// A player answers late, and meanwhile the phone rings.
func TestRestartSoundLooksAgain(t *testing.T) {
	f := newFakeRestart()
	o := f.ops()
	o.pause = func(string) error { f.mce = "ringing"; return nil }
	if no := restartSound(o); no != restartInCall || len(f.log) != 0 {
		t.Errorf("%q, did %v", no, f.log)
	}
	// refused for something else: the music must not stay paused
	f = newFakeRestart()
	o = f.ops()
	o.pause = func(string) error { delete(f.out, "list modules"); return nil }
	if no := restartSound(o); no != restartNoAnswer || !slices.Equal(f.log, []string{"play a", "play b"}) {
		t.Errorf("%q, did %v", no, f.log)
	}
}

// The unit outlives this service, which it restarts, and does the steps in
// the order that worked.
func TestRestartSoundUnit(t *testing.T) {
	b, err := os.ReadFile("../config/" + restartUnit)
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, l := range strings.Split(string(b), "\n") {
		if s, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
			steps = append(steps, s)
		}
	}
	want := []string{
		"-/usr/bin/systemctl --user restart pulseaudio.service",
		"-/usr/bin/systemctl --user try-restart sfeq.service",
		"-/usr/bin/systemctl --user try-restart appsupportaudio-spawn.service",
	}
	if !slices.Equal(steps, want) {
		t.Errorf("got %q", steps)
	}
	if strings.Contains(string(b), "[Install]") {
		t.Error("it must never start by itself")
	}
}

// The restart is what helps a device without sound, so that one is no reason
// against it.
func TestPlayingDevice(t *testing.T) {
	links := []btLink{{name: "Watch", connected: true}, {name: "Away", music: true}, {name: "Test Speaker", connected: true, music: true}}
	buds := btLink{addr: "B", name: "Test Earbuds", connected: true, music: true}
	noOut := buds
	noOut.noOut = true
	for name, c := range map[string]struct {
		links []btLink
		stuck string
		want  string
	}{
		"plays":                 {links, "", "Test Speaker"},
		"it is stuck":           {[]btLink{buds}, "B", ""},
		"it has no output":      {[]btLink{noOut}, "", ""},
		"another is stuck":      {append([]btLink{buds}, links...), "B", "Test Speaker"},
		"another has no output": {append([]btLink{noOut}, links...), "", "Test Speaker"},
		"none for music":        {links[:2], "", ""},
		"no name":               {[]btLink{{connected: true, music: true}}, "", "a Bluetooth device"},
	} {
		if got := playingDevice(c.links, func(a string) bool { return a != "" && a == c.stuck }); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// of several the one that plays is named
	two := []btLink{{addr: "A", name: "Test Radio", connected: true, music: true}, {addr: "C", name: "Test Speaker", connected: true, music: true}}
	for plays, want := range map[string]string{"C": "Test Speaker", "A": "Test Radio", "speaker": "Test Radio"} {
		l := slices.Clone(two)
		firstOf(l, plays)
		if got := playingDevice(l, func(string) bool { return false }); got != want || len(l) != 2 || l[0].addr == l[1].addr {
			t.Errorf("%s plays: %q, want %q", plays, got, want)
		}
	}
	if s := logged("Not now: Test Speaker" + restartConnecting); strings.Contains(s, "Test Speaker") {
		t.Errorf("the log has the name: %s", s)
	}
	if s := logged("Not now: Test Speaker" + restartWithDevice); strings.Contains(s, "Test Speaker") {
		t.Errorf("the log has the name: %s", s)
	}
}

func TestStartingDevice(t *testing.T) {
	now := time.Unix(1000, 0)
	pending := &pendings{}
	buds := btLink{addr: "B", name: "Test Earbuds", connected: true}
	look := func(l btLink, young bool, after time.Duration) string {
		return startingDevice([]btLink{l}, func(string) bool { return young }, pending, now.Add(after))
	}
	if d := look(buds, true, 0); d != "Test Earbuds" {
		t.Errorf("just connected: %q", d)
	}
	if d := look(buds, false, 0); d != "" {
		t.Errorf("connected, without sound: %q", d)
	}
	buds.pending = true
	if d := look(buds, false, 0); d != "Test Earbuds" {
		t.Errorf("its channel is being started: %q", d)
	}
	if d := look(buds, false, pendingFor); d != "" {
		t.Errorf("that hangs: %q", d)
	}
	if d := look(buds, false, 10*pendingFor); d == "" {
		t.Error("minutes later it is another start")
	}
	buds.pending = false
	look(buds, false, pendingFor)
	buds.pending = true
	if d := look(buds, false, 11*pendingFor); d == "" {
		t.Error("another start")
	}
	buds.connected = false
	if d := look(buds, true, 0); d != "" {
		t.Errorf("not connected: %q", d)
	}
}

// The first look at a device without an output, as from the notification while
// the app is closed: the restart is what helps it.
func TestRestartForASilentDeviceAtOnce(t *testing.T) {
	noOutputPhone(t, "Module #4\n\tName: module-policy-enforcement\n\tProperties:\n\t\tpolicy.sink_route.target = \"bta2dp\"\n")
	links := []btLink{{addr: "02:00:00:00:00:02", name: "Test Earbuds", connected: true, music: true}}
	if !markNoOutput(links) {
		t.Fatal("not known")
	}
	if d := playingDevice(links, func(string) bool { return false }); d != "" {
		t.Errorf("%s keeps it from being restarted", d)
	}
}
