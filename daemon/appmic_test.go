package main

import (
	"slices"
	"strings"
	"testing"
)

const micCards = `Card #4
	Name: bluez_card.AA_BB_CC_DD_EE_FF
	Driver: module-bluez5-device.c
	Profiles:
		a2dp_sink: High Fidelity Playback (A2DP Sink) (sinks: 1, sources: 0, priority: 40, available: yes)
		headset_head_unit: Headset Head Unit (HSP) (sinks: 1, sources: 1, priority: 30, available: yes)
		handsfree_head_unit: Handsfree Head Unit (HFP) (sinks: 1, sources: 1, priority: 30, available: yes)
		off: Off (sinks: 0, sources: 0, priority: 0, available: yes)
	Active Profile: %s
Card #1
	Name: droid_card.primary
	Profiles:
		default: Default (sinks: 1, sources: 1, priority: 100, available: yes)
	Active Profile: default
`

func TestParseCards(t *testing.T) {
	cs := parseCards(strings.Replace(micCards, "%s", "a2dp_sink", 1))
	if len(cs) != 2 {
		t.Fatalf("want 2 cards, got %+v", cs)
	}
	c := cs[0]
	if c.name != "bluez_card.AA_BB_CC_DD_EE_FF" || c.active != "a2dp_sink" ||
		!slices.Equal(c.profiles, []string{"a2dp_sink", "headset_head_unit", "handsfree_head_unit", "off"}) {
		t.Errorf("read wrong: %+v", c)
	}
}

func TestPickCallProfile(t *testing.T) {
	for _, c := range []struct {
		profiles []string
		want     string
	}{
		{[]string{"a2dp_sink", "headset_head_unit", "handsfree_head_unit"}, "handsfree_head_unit"},
		{[]string{"a2dp_sink", "headset_head_unit"}, "headset_head_unit"},
		{[]string{"a2dp_sink"}, ""},
	} {
		if got := pickCallProfile(c.profiles); got != c.want {
			t.Errorf("%v: got %q, want %q", c.profiles, got, c.want)
		}
	}
}

// fakeMic plays the sound service: one headset card, the app call's
// microphone stream on the phone's source.
type fakeMic struct {
	profile string
	log     []string
}

func (f *fakeMic) pactl(args ...string) (string, error) {
	cmd := strings.Join(args, " ")
	switch {
	case cmd == "list cards":
		return strings.Replace(micCards, "%s", f.profile, 1), nil
	case cmd == "list short sources":
		s := "0\tsource.primary_input\tmodule-droid-source.c\ts16le 1ch 48000Hz\tRUNNING\n"
		if f.profile != "a2dp_sink" {
			s += "5\tbluez_source.AA_BB_CC_DD_EE_FF." + f.profile + "\tmodule-bluez5-device.c\ts16le 1ch 16000Hz\tRUNNING\n"
		}
		return s, nil
	case cmd == "list source-outputs":
		return "Source Output #12\n\tSource: 0\n\tProperties:\n\t\tpolicy.group = \"aliencall\"\n" +
			"Source Output #13\n\tSource: 0\n\tProperties:\n\t\tpolicy.group = \"recorder\"\n", nil
	case args[0] == "set-card-profile":
		f.log = append(f.log, cmd)
		f.profile = args[2]
		return "", nil
	case args[0] == "move-source-output":
		f.log = append(f.log, cmd)
		return "", nil
	}
	return "", nil
}

func micTestOps(f *fakeMic) micOps {
	return micOps{pactl: f.pactl, switchCard: func(card string, change func() error) error { return change() }}
}

func TestAppMicHeadsetDuringAppCall(t *testing.T) {
	f := &fakeMic{profile: "a2dp_sink"}
	var m appMic
	o := micTestOps(f)
	m.step(o, true, false) // no call: nothing
	if len(f.log) != 0 {
		t.Fatalf("no call: nothing may happen, got %v", f.log)
	}
	m.step(o, true, true) // the app call starts
	m.step(o, true, true) // the next event: the source is moved only once
	want := []string{
		"set-card-profile bluez_card.AA_BB_CC_DD_EE_FF handsfree_head_unit",
		"move-source-output 12 bluez_source.AA_BB_CC_DD_EE_FF.handsfree_head_unit",
	}
	if !slices.Equal(f.log, want) {
		t.Fatalf("call start\n got %v\nwant %v", f.log, want)
	}
	f.log = nil
	m.step(o, true, false) // the call ends
	if !slices.Equal(f.log, []string{"set-card-profile bluez_card.AA_BB_CC_DD_EE_FF a2dp_sink"}) {
		t.Fatalf("call end: back to music mode, got %v", f.log)
	}
}

func TestAppMicPhoneSettingChangesNothing(t *testing.T) {
	f := &fakeMic{profile: "a2dp_sink"}
	var m appMic
	m.step(micTestOps(f), false, true)
	if len(f.log) != 0 {
		t.Fatalf("phone microphone: the headset must stay in music mode, got %v", f.log)
	}
}

func TestAppMicSettingTurnedOffDuringTheCall(t *testing.T) {
	f := &fakeMic{profile: "a2dp_sink"}
	var m appMic
	o := micTestOps(f)
	m.step(o, true, true)
	f.log = nil
	m.step(o, false, true)
	if !slices.Equal(f.log, []string{"set-card-profile bluez_card.AA_BB_CC_DD_EE_FF a2dp_sink"}) {
		t.Fatalf("got %v", f.log)
	}
}

func TestAppMicGivesUpWhenThePolicySwitchesBack(t *testing.T) {
	f := &fakeMic{profile: "a2dp_sink"}
	var m appMic
	o := micTestOps(f)
	switches := 0
	for i := 0; i < 6; i++ {
		m.step(o, true, true)
		f.profile = "a2dp_sink" // the policy puts it back at once
	}
	for _, l := range f.log {
		if strings.HasSuffix(l, "handsfree_head_unit") && strings.HasPrefix(l, "set-card-profile") {
			switches++
		}
	}
	if switches != 3 {
		t.Fatalf("want the first switch and two more tries, got %d: %v", switches, f.log)
	}
	// after the call nothing is switched back: the card already is in music mode
	f.log = nil
	m.step(o, true, false)
	if len(f.log) != 0 {
		t.Fatalf("got %v", f.log)
	}
}

func TestAppMicHeadsetWithoutCallProfile(t *testing.T) {
	f := &fakeMic{profile: "a2dp_sink"}
	var m appMic
	o := micOps{pactl: func(args ...string) (string, error) {
		out, err := f.pactl(args...)
		if strings.Join(args, " ") == "list cards" {
			out = strings.NewReplacer("\t\theadset_head_unit", "\t\tx_headset", "\t\thandsfree_head_unit", "\t\tx_handsfree").Replace(out)
		}
		return out, err
	}, switchCard: func(card string, change func() error) error { return change() }}
	m.step(o, true, true)
	if len(f.log) != 0 {
		t.Fatalf("a headset without a call profile stays as it is, got %v", f.log)
	}
}
