package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	earbuds     = "00:11:22:AA:BB:EE"
	earbudsCard = "bluez_card.00_11_22_AA_BB_EE"
)

// btScene builds what pactl reports: the card's profile ("" no card), the
// state of its sink ("" none) and whether a player plays through the
// equalizer on it.
func btScene(profile, sinkState string, player bool) trialView {
	cards, sinks, ins := "", "", ""
	if profile != "" {
		cards = "Card #9\n\tName: " + earbudsCard + "\n\tProfiles:\n\t\ta2dp_sink: x (available: yes)\n\tActive Profile: " + profile + "\n"
	}
	if sinkState != "" {
		sinks = "Sink #12\n\tState: " + sinkState + "\n\tName: bluez_sink.00_11_22_AA_BB_EE.a2dp_sink\n\tOwner Module: 40\n" +
			"Sink #13\n\tState: IDLE\n\tName: sink.sfeq_bt_00_11_22_AA_BB_EE\n\tOwner Module: 41\n\tProperties:\n\t\tdevice.master_device = \"bluez_sink.00_11_22_AA_BB_EE.a2dp_sink\"\n"
		ins = "Sink Input #58\n\tOwner Module: 41\n\tSink: 12\n\tCorked: no\n\tProperties:\n\t\tmedia.name = \"sfeq-equalizer\"\n"
		if player {
			ins += "Sink Input #59\n\tSink: 13\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"player\"\n"
		}
	}
	return viewBtCard(earbudsCard, parseCards(cards), sinks, parseInputs(ins))
}

func TestViewBtCard(t *testing.T) {
	for _, c := range []struct {
		name string
		got  trialView
		want trialView
	}{
		{"playing", btScene("a2dp_sink", "RUNNING", true), trialView{present: true, player: true, running: true}},
		{"the equalizer's own stream is no player", btScene("a2dp_sink", "RUNNING", false), trialView{present: true, running: true}},
		{"transport does not start", btScene("a2dp_sink", "SUSPENDED", true), trialView{present: true, player: true}},
		{"card off", btScene("off", "", false), trialView{}},
		{"card gone", btScene("", "", false), trialView{}},
		{"call profile", btScene("handsfree_head_unit", "", false), trialView{present: true, call: true}},
	} {
		if c.got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, c.got, c.want)
		}
	}
}

func TestTrial(t *testing.T) {
	playing, silent := btScene("a2dp_sink", "RUNNING", true), btScene("a2dp_sink", "SUSPENDED", true)
	quiet, off, call := btScene("a2dp_sink", "SUSPENDED", false), btScene("off", "", false), btScene("handsfree_head_unit", "", false)
	hung, unused := off, off
	hung.linked = true
	unused.linked, unused.channel = true, true
	// the adapter has sent this many kB in all
	sent := func(v trialView, kB int64) trialView { v.tx, v.txOK = kB*1000, true; return v }
	type at struct {
		s int
		v trialView
	}
	for _, c := range []struct {
		name     string
		switched bool
		seen     []at
		want     trialResult
	}{
		// 552 kbit/s are 69 kB a second
		{"sound flows long enough", true, []at{{1, sent(playing, 0)}, {8, sent(playing, 480)}, {15, sent(playing, 960)}, {22, sent(playing, 1440)}}, trialPassed},
		{"not long enough yet", true, []at{{1, sent(playing, 0)}, {8, sent(playing, 480)}, {12, sent(playing, 760)}}, trialOpen},
		{"pauses do not count as sound", true, []at{{40, sent(playing, 0)}, {45, sent(playing, 345)}, {50, sent(quiet, 400)}, {90, sent(quiet, 400)}, {91, sent(playing, 400)}, {96, sent(playing, 745)}}, trialOpen},
		{"the transport runs but the device takes no data", true, []at{{40, sent(playing, 0)}, {42, sent(playing, 20)}, {44, sent(playing, 20)}, {46, sent(playing, 20)}, {48, sent(playing, 20)}}, trialFailed},
		{"a short hiccup is no failure", true, []at{{40, sent(playing, 0)}, {42, sent(playing, 0)}, {44, sent(playing, 140)}, {46, sent(playing, 140)}, {48, sent(playing, 280)}}, trialOpen},
		{"data counter unknown: no quick pass", true, []at{{1, playing}, {8, playing}, {15, playing}, {22, playing}, {29, playing}}, trialOpen},
		{"data counter unknown: a long time will do", true, []at{{1, playing}, {11, playing}, {21, playing}, {31, playing}, {41, playing}, {51, playing}, {61, playing}}, trialPassed},
		{"the transport cannot start", true, []at{{60, silent}, {63, silent}, {66, silent}}, trialFailed},
		{"a normal start takes a moment", true, []at{{60, silent}, {61, playing}, {62, playing}}, trialOpen},
		{"the card goes off soon after the switch", true, []at{{10, off}}, trialFailed},
		{"the device drops while a player wants to play", false, []at{{60, silent}, {63, off}}, trialFailed},
		{"put away without playing: nothing learned", true, []at{{40, quiet}, {300, off}}, trialEnded},
		{"a short visit without a switch: nothing learned", false, []at{{2, quiet}, {10, off}}, trialEnded},
		{"hangs without a player: no music channel, still connected", false, []at{{2, quiet}, {4, hung}, {6, hung}, {10, hung}}, trialFailed},
		{"on its way out: the music channel ends first", true, []at{{40, quiet}, {42, hung}, {44, off}}, trialEnded},
		{"another Bluetooth output took over: the channel is still there", true, []at{{10, unused}}, trialEnded},
		{"a call is no failure", true, []at{{5, call}, {60, call}, {61, quiet}}, trialOpen},
	} {
		t0 := time.Unix(1000, 0)
		tr := newTrial(earbuds, "Buds", "sbc_xq_552", c.switched, t0)
		got := trialOpen
		for _, a := range c.seen {
			if got = tr.see(a.v, t0.Add(time.Duration(a.s)*time.Second)); got != trialOpen {
				break
			}
		}
		if got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFailedLevelGoesToStandard(t *testing.T) {
	for _, c := range []struct {
		name      string
		in        btTargetIn
		want, why string
	}{
		{"failed default", btTargetIn{global: "sbc_xq_453", failed: []string{"sbc_xq_453"}}, "sbc", "failed"},
		{"not the next lower one, unlike a refusal", btTargetIn{choice: "sbc_xq_552", failed: []string{"sbc_xq_552"}}, "sbc", "failed"},
		{"another level is not affected", btTargetIn{global: "sbc_xq_453", failed: []string{"sbc_xq_552"}}, "sbc_xq_453", "default"},
		{"refused, and the next one failed", btTargetIn{global: "sbc_xq_552", refused: []string{"sbc_xq_552"}, failed: []string{"sbc_xq_453"}}, "sbc", "failed"},
	} {
		if got, why := pickTarget(c.in); got != c.want || why != c.why {
			t.Errorf("%s: %s (%s), want %s (%s)", c.name, got, why, c.want, c.why)
		}
	}
}

// reload is a restart of the service: the settings come from the file.
func reload(t *testing.T) {
	b, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var s settings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	cur = s
	mu.Unlock()
}

func TestFailureIsKept(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat", BtCodec: "sbc_xq_552"})
	setTrial(earbuds, "sbc_xq_552")
	if !failLevel(earbuds, "sbc_xq_552") {
		t.Error("the first failure must be reported as new: the user is told")
	}
	if failLevel(earbuds, "sbc_xq_552") {
		t.Error("the same failure again is not new: the user is told once")
	}
	reload(t)
	if d := btDeviceRecord(earbuds); !slices.Equal(d.Failed, []string{"sbc_xq_552"}) || d.Trial != "" {
		t.Errorf("after a restart: %+v", d)
	}
	// the app sends its settings, also with another default level
	if err := (api{}).Set(`{"enabled":false,"preset":"flat","btCodec":"sbc_xq_453"}`); err != nil {
		t.Fatal(err)
	}
	if d := btDeviceRecord(earbuds); len(d.Failed) != 1 {
		t.Errorf("a new default level must not forget a failure: %+v", d)
	}
	// only choosing that very level for this device tries it again
	_ = (api{}).SetBtDeviceCodec(earbuds, "")
	if d := btDeviceRecord(earbuds); len(d.Failed) != 1 {
		t.Errorf("following the default must not forget a failure: %+v", d)
	}
	_ = (api{}).SetBtDeviceCodec(earbuds, "sbc_xq_552")
	if d := btDeviceRecord(earbuds); len(d.Failed) != 0 || d.Codec != "sbc_xq_552" {
		t.Errorf("chosen again: %+v", d)
	}
	// it fails again: the choice goes back to Standard, so that it can be
	// chosen once more in the app
	failLevel(earbuds, "sbc_xq_552")
	if d := btDeviceRecord(earbuds); d.Codec != "sbc" || len(d.Failed) != 1 || len(d.Proven) != 0 {
		t.Errorf("failed after a choice: %+v", d)
	}
}

func TestTrialOfAProvenLevel(t *testing.T) {
	// a level that worked before is still watched at every connection (one
	// earbud alone may not cope with it), but only silence counts then
	t0 := time.Unix(1000, 0)
	silent, playing, off := btScene("a2dp_sink", "SUSPENDED", true), btScene("a2dp_sink", "RUNNING", true), btScene("off", "", false)
	run := func(proven bool, views ...trialView) trialResult {
		tr := newTrial(earbuds, "Buds", "sbc_xq_552", true, t0)
		tr.proven = proven
		got := trialOpen
		for i, v := range views {
			if got = tr.see(v, t0.Add(time.Duration(40+2*i)*time.Second)); got != trialOpen {
				break
			}
		}
		return got
	}
	if got := run(true, playing, off); got != trialEnded {
		t.Errorf("proven and put away while playing: %v", got)
	}
	if got := run(true, silent, silent, silent, silent, silent); got != trialOpen {
		t.Errorf("proven: more patience, got %v", got)
	}
	if got := run(true, silent, silent, silent, silent, silent, silent, silent, silent, silent); got != trialFailed {
		t.Errorf("proven but silent now: %v", got)
	}
	flows := func(kB int64) trialView { v := playing; v.tx, v.txOK = kB*1000, true; return v }
	if got := run(false, flows(0), flows(140), off); got != trialEnded {
		t.Errorf("the sound flowed until the device was put away: nothing learned, got %v", got)
	}
	if got := run(false, flows(0), flows(0), off); got != trialFailed {
		t.Errorf("dropped while no data went out: %v", got)
	}
}

func TestTrialCutShortByARestart(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat", BtDevices: map[string]btDevice{soundcore: {Codec: "sbc"}}})
	setTrial(earbuds, "sbc_xq_552")
	reload(t)
	failOpenTrials()
	if d := btDeviceRecord(earbuds); !slices.Contains(d.Failed, "sbc_xq_552") || d.Trial != "" {
		t.Errorf("a trial the service did not survive counts as failed: %+v", d)
	}
	if d := btDeviceRecord(soundcore); len(d.Failed) != 0 || d.Codec != "sbc" {
		t.Errorf("other devices stay as they are: %+v", d)
	}
}

func TestStoppingTheServiceEndsAQuietTrial(t *testing.T) {
	t0 := time.Unix(1000, 0)
	for _, c := range []struct {
		name string
		v    trialView
		s    int
		want bool
	}{
		{"nothing played", btScene("a2dp_sink", "SUSPENDED", false), 60, false},
		{"sound flows", btScene("a2dp_sink", "RUNNING", true), 60, false},
		{"no sound although a player plays", btScene("a2dp_sink", "SUSPENDED", true), 60, true},
		{"right after the switch", btScene("a2dp_sink", "SUSPENDED", false), 5, true},
	} {
		tr := newTrial(earbuds, "Buds", "sbc_xq_552", true, t0)
		now := t0.Add(time.Duration(c.s) * time.Second)
		tr.see(c.v, now)
		if got := tr.suspect(now); got != c.want {
			t.Errorf("%s: suspect %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPassedLevelIsNotTriedAgain(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	setTrial(earbuds, "sbc_xq_552")
	passLevel(earbuds, "sbc_xq_552")
	reload(t)
	d := btDeviceRecord(earbuds)
	if !slices.Contains(d.Proven, "sbc_xq_552") || d.Trial != "" || needsTrial(d, "sbc_xq_552") {
		t.Errorf("record: %+v", d)
	}
	if !needsTrial(d, "sbc_xq_453") || needsTrial(d, "sbc") || needsTrial(d, "aptx") {
		t.Error("another higher level still needs a trial, Standard and other codecs never")
	}
}

func TestChoosingALevelTriesItAnew(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	passLevel(earbuds, "sbc_xq_552")
	_ = (api{}).SetBtDeviceCodec(earbuds, "sbc_xq_552")
	if d := btDeviceRecord(earbuds); !needsTrial(d, "sbc_xq_552") {
		t.Errorf("a level the user picks goes through the trial again: %+v", d)
	}
}

func TestAdapterOf(t *testing.T) {
	for in, want := range map[string]int{testDev: 0, "/org/bluez/hci1/dev_00_11_22_AA_BB_CC": 1, "/org/bluez": -1, "": -1} {
		if got := adapterOf(in); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

func TestSentBytes(t *testing.T) {
	b := make([]byte, hciInfoLen)
	b[hciByteTx], b[hciByteTx+1] = 0x0c, 0x94
	if got := sentBytes(b); got != 0x940c {
		t.Errorf("%x", got)
	}
}

func TestSettleWait(t *testing.T) {
	for _, c := range []struct {
		name                    string
		have, target, transport string
		corrected               bool
		want                    time.Duration
	}{
		{"a level that is too high is corrected quickly", "sbc_xq_552", "sbc", "idle", false, btQuick},
		{"also when BlueZ tells no state", "sbc_xq_552", "sbc", "", false, btQuick},
		{"not while the transport is being set up", "sbc_xq_552", "sbc", "pending", false, btSettle},
		{"only once per connection", "sbc_xq_552", "sbc", "idle", true, btSettle},
		{"going up takes its time", "sbc", "sbc_xq_552", "idle", false, btSettle},
		{"nothing to do", "sbc", "sbc", "idle", false, btSettle},
	} {
		if got := settleWait(c.have, c.target, c.transport, c.corrected); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEqualizerWaitsForTheCorrection(t *testing.T) {
	h := btHold{}
	t0 := time.Unix(1000, 0)
	if !h.wait("bt", "sbc_xq_552", "sbc", t0) || !h.wait("bt", "sbc_xq_552", "sbc", t0.Add(5*time.Second)) {
		t.Error("the equalizer starts the transport: not while the level is still to be corrected")
	}
	if h.wait("bt", "sbc_xq_552", "sbc", t0.Add(btHoldMax)) {
		t.Error("never wait forever")
	}
	h = btHold{}
	if h.wait("bt", "sbc", "sbc_xq_552", t0) || h.wait("bt", "sbc", "sbc", t0) || h.wait("bt", "", "sbc", t0) {
		t.Error("nothing to correct: load at once")
	}
}

func TestTransportState(t *testing.T) {
	o := testObjects(nil)
	o[testDev+"/fd3"]["org.bluez.MediaTransport1"]["State"] = v("pending")
	if info, _ := deviceInfo(o, soundcore); info.transport != "pending" {
		t.Errorf("transport state %q", info.transport)
	}
}

func TestStrayBtEqualizer(t *testing.T) {
	sinks := "Sink #0\n\tName: sink.deep_buffer\n\tOwner Module: 4\n" +
		"Sink #17\n\tName: bluez_sink.00_11_22_AA_BB_EE.a2dp_sink\n\tOwner Module: 40\n" +
		"Sink #13\n\tName: sink.sfeq_bt_00_11_22_AA_BB_EE\n\tOwner Module: 41\n"
	own := func(sink string) []input {
		return parseInputs("Sink Input #58\n\tOwner Module: 41\n\tSink: " + sink + "\n\tCorked: yes\n\tProperties:\n\t\tmedia.name = \"sfeq-equalizer\"\n")
	}
	got := strayBtEqs(parseSinks(sinks), own("0"))
	if len(got) != 1 || got["58"] != "bluez_sink.00_11_22_AA_BB_EE.a2dp_sink" {
		t.Errorf("left on the phone output by a switch that failed: %v", got)
	}
	if got := strayBtEqs(parseSinks(sinks), own("17")); len(got) != 0 {
		t.Errorf("in its place: %v", got)
	}
	if got := strayBtEqs(parseSinks(strings.Replace(sinks, "bluez_sink.00", "bluez_sink.99", 1)), own("0")); len(got) != 0 {
		t.Errorf("its headphones are not there: %v", got)
	}
}
