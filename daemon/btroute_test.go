package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const btRouteSinks = "Sink #1\n\tName: sink.deep_buffer\n\tOwner Module: 2\nSink #3\n\tName: sink.sfeq\n\tOwner Module: 9\n\tProperties:\n\t\tdevice.master_device = \"sink.deep_buffer\"\nSink #4\n\tName: bluez_sink.00_11_22_AA_BB_CC.PROFILE\n\tOwner Module: 12\n"

// loads says on which outputs route() loads an equalizer in 20 minutes.
func loads(t *testing.T, profile, group string, works bool) (on []string) {
	f := useFakeSound(t)
	usePactl(t, func(a ...string) (string, error) {
		switch strings.Join(a, " ") {
		case "list sinks":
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
		if works {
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
	for range 1200 {
		f.Lock()
		f.at = f.at.Add(time.Second)
		f.Unlock()
		route()
	}
	return on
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

func TestIsBtMusic(t *testing.T) {
	for sink, want := range map[string]bool{"bluez_sink.00_11_22_AA_BB_CC.a2dp_sink": true, "bluez_sink.00_11_22_AA_BB_CC": true,
		"bluez_sink.00_11_22_AA_BB_CC.handsfree_head_unit": false, "bluez_sink.00_11_22_AA_BB_CC.headset_head_unit": false, "sink.primary_output": false} {
		if isBtMusic(sink) != want {
			t.Errorf("%s: want %v", sink, want)
		}
	}
}
