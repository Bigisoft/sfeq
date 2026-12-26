package main

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// goneScene: the equalizer of a device whose own output is gone. where is
// the sink its stream plays on, "" for no stream; bt whether the device's
// output exists.
func goneScene(where string, bt bool) ([]sinkInfo, []input) {
	sinks := "Sink #0\n\tName: sink.deep_buffer\n\tOwner Module: 4\n" +
		"Sink #3\n\tName: sink.sfeq\n\tOwner Module: 5\n\tProperties:\n\t\tdevice.master_device = \"sink.deep_buffer\"\n" +
		"Sink #9\n\tName: " + standinSink + "\n\tOwner Module: 42\n" +
		"Sink #13\n\tName: sink.sfeq_bt_00_11_22_AA_BB_EE_r12ab\n\tOwner Module: 41\n\tProperties:\n\t\tdevice.master_device = \"bluez_sink.00_11_22_AA_BB_EE.a2dp_sink\"\n\t\tdevice.ladspa.label = \"sfeq_bt1\"\n"
	if bt {
		sinks += "Sink #17\n\tName: bluez_sink.00_11_22_AA_BB_EE.a2dp_sink\n\tOwner Module: 40\n"
	}
	ins := "Sink Input #60\n\tSink: 13\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
	if where != "" {
		ins += "Sink Input #58\n\tOwner Module: 41\n\tSink: " + where + "\n\tCorked: no\n\tProperties:\n\t\tmedia.name = \"sfeq-equalizer\"\n"
	}
	return parseSinks(sinks), parseInputs(ins)
}

func TestGoneBtEqualizer(t *testing.T) {
	for _, c := range []struct {
		name, where string
		bt, gone    bool
	}{
		{"it plays on the phone's speaker", "0", false, true},
		{"its stream ended with the output", "", false, true},
		{"in the middle of a switch", "9", false, false},
		{"on an output that just appeared", "77", false, false},
		{"on its device", "17", true, false},
		{"the device is back, its stream not yet", "0", true, false},
	} {
		sk, ins := goneScene(c.where, c.bt)
		if got := goneBtEqs(sk, ins)["13"]; got != c.gone {
			t.Errorf("%s: %v", c.name, got)
		}
		_, there := btOutputs(withoutSinks(sk, goneBtEqs(sk, ins)), nil)[earbuds]
		if there == c.gone {
			t.Errorf("%s: an output in use: %v", c.name, there)
		}
	}
}

func TestMusicLeavesAGoneBtEqualizer(t *testing.T) {
	sk, ins := goneScene("0", false)
	if got := playersOn(goneBtEqs(sk, ins), ins); !slices.Equal(got, []string{"60"}) {
		t.Errorf("the players, not the equalizer's own stream: %v", got)
	}
}

func TestReleaseToAnOutputThatExists(t *testing.T) {
	names := []string{"sink.sfeq", "sink.sfeq_bt_00_11_22_AA_BB_EE_r12ab"}
	phone := func() string { return "sink.deep_buffer" }
	sk, _ := goneScene("0", false)
	if got, want := releaseTargets(sk, names, phone), map[string]string{"3": "sink.deep_buffer", "13": "sink.deep_buffer"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the headphones' output is gone: %v", got)
	}
	sk, _ = goneScene("17", true)
	if got := releaseTargets(sk, names, phone)["13"]; got != "bluez_sink.00_11_22_AA_BB_EE.a2dp_sink" {
		t.Errorf("it is there: %v", got)
	}
	sk, _ = goneScene("0", false)
	if got := releaseTargets(sk, names, func() string { return "" }); len(got) != 1 {
		t.Errorf("no output known: leave it: %v", got)
	}
}

func TestNoOutputForADevice(t *testing.T) {
	off := []cardInfo{{name: earbudsCard, active: "off", profiles: []string{"a2dp_sink", "off"}}}
	on := []cardInfo{{name: earbudsCard, active: "a2dp_sink", profiles: []string{"a2dp_sink", "off"}}}
	speaker := "Sink #1\n\tName: sink.primary_output\n\tActive Port: output-speaker\n"
	wired := "Sink #1\n\tName: sink.primary_output\n\tActive Port: output-wired_headphone\n"
	other := speaker + "Sink #8\n\tName: bluez_sink.00_11_22_DD_EE_FF.a2dp_sink\n"
	for _, c := range []struct {
		name  string
		cards []cardInfo
		sinks string
		want  cardOut
	}{
		{"its card is off, the music is on the speaker", off, speaker, cardNone},
		{"the sound service does not know it", nil, speaker, cardNone},
		{"wired headphones are in use", off, wired, cardElsewhere},
		{"another Bluetooth device is in use", off, other, cardElsewhere},
		{"music mode", on, speaker, cardFine},
	} {
		if got := cardOutput(earbudsCard, c.cards, c.sinks, "sink.primary_output"); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// Connected with a music channel that BlueZ calls idle, but the sound
// service cannot use it: that is no sound either.
func TestChannelWithoutAnOutputIsSilent(t *testing.T) {
	n, t0 := noMusic{}, time.Unix(1000, 0)
	l := btLink{addr: earbuds, name: "Buds", connected: true, music: true, noOut: true}
	at := func(s int) []string { return n.look([]btLink{l}, t0.Add(time.Duration(s)*time.Second)) }
	if got := at(0); len(got) != 0 {
		t.Errorf("it may take a moment: %v", got)
	}
	if got := at(12); !slices.Equal(got, []string{earbuds}) {
		t.Errorf("no sound can go to it: %v", got)
	}
	l.noOut = false
	if got := at(14); len(got) != 0 {
		t.Errorf("it is back: %v", got)
	}
}

// ---------- a level that is not to blame ----------

func TestALevelThatIsNotToBlame(t *testing.T) {
	settingsPath = t.TempDir() + "/settings.json"
	old := cur
	defer func() { cur = old }()
	const l = "sbc_xq_453"
	rec := func() btDevice { return btDeviceRecord(earbuds) }
	cur = settings{BtDevices: map[string]btDevice{earbuds: {Codec: l, Proven: []string{l}}}}
	was := rec()
	failLevel(earbuds, l)
	if !worksElse(was, l) {
		t.Fatal("it worked before: Standard may not start either")
	}
	excuseLevel(earbuds, l, was.Codec == l)
	if d := rec(); len(d.Failed) != 0 || !slices.Equal(d.Proven, []string{l}) || d.Codec != l {
		t.Errorf("as before the failure: %+v", d)
	}
	// it may be the level after all: not again and again
	if worksElse(rec(), l) {
		t.Error("a second time in a row counts")
	}
	passLevel(earbuds, l)
	if !worksElse(rec(), l) {
		t.Error("it played in between: count anew")
	}
	// the user chose Standard meanwhile
	failLevel(earbuds, l)
	saveBtDevice(earbuds, func(d *btDevice) { d.Codec = "sbc" })
	excuseLevel(earbuds, l, true)
	if d := rec(); d.Codec != "sbc" {
		t.Errorf("the user's choice stays: %+v", d)
	}
	// an untried level can freeze a device so that nothing starts any more
	if worksElse(btDevice{}, "sbc_xq_552") {
		t.Error("a level that never worked is to blame")
	}
}
