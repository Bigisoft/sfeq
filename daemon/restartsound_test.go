package main

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type fakeRestart struct {
	out     map[string]string
	mce     string
	log     []string
	err     error
	device  string
	noBluez error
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
		playing:   func() []string { return []string{"a", "b"} },
		pause:     func(n string) error { f.log = append(f.log, "pause "+n); return nil },
		play:      func(n string) error { f.log = append(f.log, "play "+n); return nil },
		sleep:     func(time.Duration) {},
		start:     func() error { f.log = append(f.log, "start"); return f.err },
		bluetooth: func() (string, error) { return f.device, f.noBluez },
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
		"BlueZ hangs":                {func(f *fakeRestart) { f.noBluez = errors.New("no answer") }, "Bluetooth does not answer"},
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

// Also one that is silent: found by the new sound service before that is ready,
// it stays without its music profile.
func TestConnectedDevice(t *testing.T) {
	radio := btLink{addr: "A", name: "Test Radio", connected: true, music: true}
	silent := btLink{addr: "B", name: "Test Earbuds", connected: true}
	for name, c := range map[string]struct {
		links []btLink
		plays string
		want  string
	}{
		"plays":                         {[]btLink{radio}, "A", "Test Radio"},
		"no music channel":              {[]btLink{silent}, "", "Test Earbuds"},
		"no output":                     {[]btLink{{name: "Test Earbuds", connected: true, music: true, noOut: true}}, "", "Test Earbuds"},
		"not connected":                 {[]btLink{{name: "Test Earbuds", music: true}}, "", ""},
		"none":                          {nil, "", ""},
		"no name":                       {[]btLink{{connected: true}}, "", "a Bluetooth device"},
		"of several the one that plays": {[]btLink{silent, radio}, "A", "Test Radio"},
	} {
		firstOf(c.links, c.plays)
		if got := connectedDevice(c.links); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if s := logged("Not now: Test Speaker" + restartWithDevice); strings.Contains(s, "Test Speaker") {
		t.Errorf("the log has the name: %s", s)
	}
}

// It connects while the players stop: looked at again right before the restart.
func TestADeviceConnectsBeforeTheRestart(t *testing.T) {
	f := newFakeRestart()
	o := f.ops()
	o.sleep = func(time.Duration) { f.device = "Test Earbuds" }
	if no := restartSound(o); !strings.Contains(no, "Test Earbuds is connected") || slices.Contains(f.log, "start") {
		t.Errorf("%q, did %v", no, f.log)
	}
}

func TestBluezGone(t *testing.T) {
	for name, want := range map[string]bool{"org.freedesktop.DBus.Error.ServiceUnknown": true,
		"org.freedesktop.DBus.Error.NameHasNoOwner": true, "org.freedesktop.DBus.Error.NoReply": false} {
		if bluezGone(dbus.Error{Name: name}) != want {
			t.Error(name)
		}
	}
	if bluezGone(nil) || bluezGone(errors.New("a timeout")) {
		t.Error("not known is not gone")
	}
}
