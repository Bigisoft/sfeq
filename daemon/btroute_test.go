package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const btRouteSinks = "Sink #1\n\tName: sink.deep_buffer\n\tOwner Module: 2\nSink #3\n\tName: sink.sfeq\n\tOwner Module: 9\n\tProperties:\n\t\tdevice.master_device = \"sink.deep_buffer\"\nSink #4\n\tName: bluez_sink.00_11_22_AA_BB_CC.PROFILE\n\tOwner Module: 12\n"

// loads says on which outputs route() loads an equalizer in 20 minutes.
func loads(t *testing.T, profile, group string, works bool) (on []string) {
	on, _ = lateLoads(t, profile, func(n int) (string, bool) { return group, works })
	return on
}

// lateLoads: at says what plays in second n and whether loading works then.
// moved: the music went over to the equalizer.
func lateLoads(t *testing.T, profile string, at func(n int) (group string, works bool)) (on []string, moved bool) {
	f := useFakeSound(t)
	var l sync.Mutex
	group, works := at(0)
	there := false
	usePactl(t, func(a ...string) (string, error) {
		l.Lock()
		defer l.Unlock()
		if a[0] == "move-sink-input" {
			moved = moved || a[1] == "6" && strings.HasPrefix(a[2], btPrefix)
		}
		switch strings.Join(a, " ") {
		case "list sinks":
			if there {
				return strings.Replace(btRouteSinks, "PROFILE", profile, 1) + "Sink #8\n\tName: " + btPrefix + "00_11_22_AA_BB_CC\n\tOwner Module: 13\n", nil
			}
			return strings.Replace(btRouteSinks, "PROFILE", profile, 1), nil
		case "list sink-inputs":
			return "Sink Input #5\n\tOwner Module: 9\n\tSink: 1\n\tCorked: no\n\tProperties:\n\t\tmedia.name = \"sfeq-equalizer\"\n\t\tpolicy.group = \"internal\"\n" +
				"Sink Input #6\n\tSink: 4\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"" + group + "\"\n", nil
		}
		return "", nil
	})
	routeMu.Lock()
	oldID, oldLoad := eqIdentity, loadBtSink
	eqIdentity = func() (identity, bool, bool) { return identity{}, true, true }
	loadBtSink = func(_, sink, _ string, _ int, _ identity) error {
		on = append(on, sink)
		l.Lock()
		defer l.Unlock()
		if there = works; works {
			looks.changed(true)
			return nil
		}
		return errors.New("busy")
	}
	routeMu.Unlock()
	t.Cleanup(func() {
		routeMu.Lock()
		defer routeMu.Unlock()
		eqIdentity, loadBtSink = oldID, oldLoad
		clear(failedBt)
		sweepAgain.Store(false)
	})
	looks.changed(true)
	for n := range 1200 {
		l.Lock()
		if g, w := at(n); g != group || w != works {
			group, works = g, w
			looks.stale("sink-inputs")
		}
		l.Unlock()
		f.Lock()
		f.at = f.at.Add(time.Second)
		f.Unlock()
		route()
	}
	l.Lock()
	defer l.Unlock()
	return on, moved
}

func TestEqualizerOnlyOnMusicOutputs(t *testing.T) {
	if got := loads(t, "a2dp_sink", "player", false); len(got) == 0 {
		t.Error("none on the music output")
	}
	for _, p := range []string{"handsfree_head_unit", "headset_head_unit"} {
		if got := loads(t, p, "player", false); len(got) != 0 {
			t.Errorf("%s: loaded on %v", p, got)
		}
	}
	if got := loads(t, "a2dp_sink", "othercall", false); len(got) != 0 {
		t.Errorf("during a call: %v", got)
	}
}

func TestFailedBluetoothOutputIsTriedAgain(t *testing.T) {
	if got := loads(t, "a2dp_sink", "player", false); len(got) != 1+len(btFailWaits) {
		t.Errorf("tried %d times in 20 minutes", len(got))
	}
}

// Music that plays already goes over to an equalizer that comes late.
func TestLateEqualizerGetsTheMusic(t *testing.T) {
	for name, at := range map[string]func(n int) (string, bool){
		"at once":              func(int) (string, bool) { return "player", true },
		"the first try failed": func(n int) (string, bool) { return "player", n > 5 },
	} {
		if on, moved := lateLoads(t, "a2dp_sink", at); len(on) == 0 || !moved {
			t.Errorf("%s: loaded %d times, music moved: %v", name, len(on), moved)
		}
	}
}

// The equalizer brings a stream of its own to the device: not while its music
// channel is just being set up or started.
func TestTheEqualizerWaitsForTheChannel(t *testing.T) {
	old := bluez
	defer func() { bluez = old }()
	state := "pending"
	bluez = stubBluez{func() btDeviceInfo { return btDeviceInfo{adapter: -1, transport: state} }}
	defer func() {
		routeMu.Lock()
		defer routeMu.Unlock()
		if channelTimer != nil {
			channelTimer.Stop()
		}
	}()
	if got := loads(t, "a2dp_sink", "player", true); len(got) != 0 {
		t.Errorf("loaded %d times", len(got))
	}
	if channelTimer == nil {
		t.Error("nobody looks again")
	}
	for _, state = range []string{"active", "idle", ""} {
		if got := loads(t, "a2dp_sink", "player", true); len(got) == 0 {
			t.Errorf("%q: not loaded", state)
		}
	}
}

// Connecting and disconnecting is the user's to do.
func TestNoConnectionIsMadeOrEnded(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	bad := regexp.MustCompile(`"(org\.bluez\.)?(Device1\.)?(Connect|ConnectProfile|Disconnect|DisconnectProfile|Pair|RemoveDevice)"`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || strings.HasSuffix(f, "_test.go") {
			continue
		}
		if m := bad.Find(b); m != nil {
			t.Errorf("%s: %s", f, m)
		}
	}
}

func TestIsBtMusic(t *testing.T) {
	for sink, want := range map[string]bool{"bluez_sink.00_11_22_AA_BB_CC.a2dp_sink": true, "bluez_sink.00_11_22_AA_BB_CC": true,
		"bluez_sink.00_11_22_AA_BB_CC.handsfree_head_unit": false, "bluez_sink.00_11_22_AA_BB_CC.headset_head_unit": false, "sink.primary_output": false} {
		if isBtMusic(sink) != want {
			t.Errorf("%s: want %v", sink, want)
		}
	}
}
