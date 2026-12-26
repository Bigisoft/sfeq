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
	card := func(active string) []cardInfo {
		return []cardInfo{{name: earbudsCard, active: active, profiles: []string{"a2dp_sink", "off"}}}
	}
	const own, other = "bluez_sink.00_11_22_AA_BB_EE.a2dp_sink", "bluez_sink.00_11_22_DD_EE_FF.a2dp_sink"
	for _, c := range []struct {
		name  string
		cards []cardInfo
		sink  string
		to    string
		want  cardOut
	}{
		{"its card is off although media goes there", card("off"), "", "bta2dp", cardNone},
		{"its card is off, the music is on the speaker", card("off"), "", "ihf", cardNone},
		{"the sound service does not know it", nil, "", "bta2dp", cardNone},
		{"in music mode, but without an output", card("a2dp_sink"), "", "bta2dp", cardNone},
		{"wired headphones are in use", card("off"), "", "headphone", cardElsewhere},
		{"another Bluetooth device is in use", card("off"), other, "bta2dp", cardElsewhere},
		{"a call on the speaker", card("off"), "", "ihfforcall", cardCall},
		{"an app call on the earpiece", card("off"), "", "earpieceforalien", cardCall},
		{"a call on the device", card("handsfree_head_unit"), "", "bthfpforcall", cardCall},
		{"music mode", card("a2dp_sink"), own, "bta2dp", cardFine},
		{"music for Android apps", card("a2dp_sink"), own, "bta2dpforalien", cardFine},
	} {
		sk := []sinkInfo{{idx: "1", name: "sink.primary_output"}}
		if c.sink != "" {
			sk = append(sk, sinkInfo{idx: "2", name: c.sink})
		}
		if got := cardOutput(earbudsCard, c.cards, sk, c.to); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPlayersLeaveAndComeBack(t *testing.T) {
	defer func() { clear(displaced); tracker.reset() }()
	sk, ins := goneScene("0", false)
	var moves []string
	after := leaveGoneEqs(sk, ins, "sink.sfeq", func(id, to string) error { moves = append(moves, id+" "+to); return nil })
	if !slices.Equal(moves, []string{"60 sink.sfeq"}) || after[0].sink != "3" || after[1].sink != "0" {
		t.Fatalf("only the player, to the phone's equalizer: %v %+v", moves, after)
	}
	back := func(sk []sinkInfo, ins []input) (map[string]string, []string) {
		return displacedBack(sk, ins, displaced, "sink.deep_buffer")
	}
	if b, f := back(sk, after); len(b)+len(f) != 0 {
		t.Errorf("the output is still gone: %v %v", b, f)
	}
	sk, _ = goneScene("0", true)
	if b, _ := back(sk, after); b["60"] != "bluez_sink.00_11_22_AA_BB_EE.a2dp_sink" {
		t.Errorf("the output is back: %v", b)
	}
	other := []sinkInfo{{idx: "3", name: "sink.sfeq"}, {idx: "20", name: "bluez_sink.00_11_22_DD_EE_FF.a2dp_sink"}}
	if b, _ := back(other, after); len(b) != 0 {
		t.Errorf("another device: %v", b)
	}
	if _, f := back(sk, parseInputs("Sink Input #60\n\tSink: 17\n")); !slices.Equal(f, []string{"60"}) {
		t.Errorf("the policy moved it already: %v", f)
	}
	if _, f := back(sk, nil); !slices.Equal(f, []string{"60"}) {
		t.Errorf("it ended: %v", f)
	}
}

func TestOldLookDoesNotWarnAtOnce(t *testing.T) {
	t0 := time.Unix(1000, 0)
	l := []btLink{{addr: earbuds, connected: true}}
	n := noMusic{}
	n.look(l, t0) // a short gap, then nobody looks
	n.refresh(t0, t0.Add(time.Minute))
	if got := n.look(l, t0.Add(time.Minute)); len(got) != 0 {
		t.Errorf("it may have been fine in between: %v", got)
	}
	n.look(l, t0.Add(72*time.Second))
	n.refresh(t0.Add(72*time.Second), t0.Add(200*time.Second))
	if got := n.look(l, t0.Add(200*time.Second)); len(got) != 1 {
		t.Errorf("it was silent for good: say so at once: %v", got)
	}
}

func TestWhenStandardDidNotStartEither(t *testing.T) {
	off := cardIsOff
	off.standard = true
	stuck := fine
	stuck.standard, stuck.waits = true, true
	at453 := cardIsOff // not Standard: it proves nothing
	run := func(v recoverView, after recoverView) (bool, recoverAct) {
		t0, r := time.Unix(1000, 0), newRecover("Buds", time.Unix(1000, 0))
		w := v
		for s := 0; s < 300; s += 2 {
			switch a := r.next(w, t0.Add(time.Duration(s)*time.Second)); a {
			case recoverDisconnect:
				w = unlinked
			case recoverConnect:
				w = after
			case recoverDone, recoverStop, recoverGiveUp:
				return r.std, a
			}
		}
		return r.std, ""
	}
	for _, c := range []struct {
		name     string
		v, after recoverView
		std      bool
		end      recoverAct
	}{
		{"it never starts", off, off, true, recoverGiveUp},
		{"a reconnect helps", off, fine, true, recoverDone},
		{"a player waits and nothing starts", stuck, stuck, true, recoverGiveUp},
		{"it was never at Standard", at453, at453, false, recoverGiveUp},
		{"no music channel at all", lost, lost, false, recoverGiveUp},
		{"it works", fine, fine, false, recoverDone},
	} {
		if std, end := run(c.v, c.after); std != c.std || end != c.end {
			t.Errorf("%s: %v %q, want %v %q", c.name, std, end, c.std, c.end)
		}
	}
}

func TestTwoLevelsInDoubt(t *testing.T) {
	settingsPath = t.TempDir() + "/settings.json"
	old := cur
	defer func() { cur = old; stopRecover(earbuds) }()
	const top, high = "sbc_xq_552", "sbc_xq_453"
	setup := func() []doubt {
		cur = settings{BtDevices: map[string]btDevice{earbuds: {Codec: top, Proven: []string{high, top}}}}
		stopRecover(earbuds)
		if addDoubt(earbuds, doubt{level: top}) {
			t.Fatal("no recovery runs: tell at once")
		}
		startRecover(earbuds, "Buds")
		failLevel(earbuds, top)
		failLevel(earbuds, high)
		addDoubt(earbuds, doubt{level: top, back: high, chosen: true, isNew: true})
		addDoubt(earbuds, doubt{level: high, back: "sbc", isNew: true})
		return recovery.doubts[earbuds]
	}
	if tell := judgeDoubts(earbuds, setup(), true); tell != nil {
		t.Errorf("nothing to tell: %+v", tell)
	}
	if d := btDeviceRecord(earbuds); len(d.Failed) != 0 || len(d.Proven) != 2 || d.Codec != top {
		t.Errorf("both as before: %+v", d)
	}
	if tell := judgeDoubts(earbuds, setup(), false); tell == nil || tell.back != "sbc" {
		t.Errorf("where it is now: %+v", tell)
	}
	if d := btDeviceRecord(earbuds); len(d.Failed) != 2 {
		t.Errorf("both failed: %+v", d)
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
