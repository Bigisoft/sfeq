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

// trialRun lets a trial of the highest level see one look after another.
type trialRun struct {
	tr   *btTrial
	now  time.Time
	sent int64
	got  trialResult
}

func newTrialRun(switched, proven bool) *trialRun {
	t0 := time.Unix(1000, 0)
	r := &trialRun{tr: newTrial(earbuds, "Buds", "sbc_xq_552", switched, t0), now: t0, got: trialOpen}
	r.tr.proven = proven
	return r
}

// see looks every step seconds for so many seconds; the adapter sends kbps
// (-1: its counter cannot be read).
func (r *trialRun) see(v trialView, seconds, step int, kbps int64) *trialRun {
	for s := 0; s < seconds && r.got == trialOpen; s += step {
		r.now = r.now.Add(time.Duration(step) * time.Second)
		if kbps >= 0 {
			r.sent += kbps * 125 * int64(step)
			v.tx, v.txOK = r.sent, true
		}
		r.got = r.tr.see(v, r.now)
	}
	return r
}

// hang: a look got no answer from the sound service.
func (r *trialRun) hang() *trialRun { r.tr.hung = true; return r }

func TestTrial(t *testing.T) {
	playing, silent := btScene("a2dp_sink", "RUNNING", true), btScene("a2dp_sink", "SUSPENDED", true)
	quiet, off, call := btScene("a2dp_sink", "SUSPENDED", false), btScene("off", "", false), btScene("handsfree_head_unit", "", false)
	idle, hung, unused, cut := quiet, off, off, off
	idle.idle, hung.linked, cut.byPhone = true, true, true
	unused.linked, unused.channel = true, true
	timeout := off
	timeout.lost = true
	on := func() *trialRun { return newTrialRun(true, false) }
	for _, c := range []struct {
		name string
		run  *trialRun
		want trialResult
	}{
		{"music, and the device answers the pause", on().see(playing, 126, 2, 552).see(idle, 24, 2, 0), trialPassed},
		{"the pause has not lasted long enough", on().see(playing, 126, 2, 552).see(idle, 16, 2, 0), trialOpen},
		{"music again after a short pause", on().see(playing, 126, 2, 552).see(idle, 6, 2, 0).see(playing, 6, 2, 552), trialPassed},
		{"music without a pause", on().see(playing, 600, 2, 552), trialOpen},
		{"a pause BlueZ does not call idle", on().see(playing, 126, 2, 552).see(quiet, 60, 2, 0), trialOpen},
		{"no answer to the pause: BlueZ removes the channel", on().see(playing, 126, 2, 552).see(idle, 12, 2, 0).see(hung, 8, 2, 0), trialFailed},
		{"no answer to the first pause after a second", on().see(playing, 4, 2, 552).see(idle, 20, 2, 0).see(hung, 8, 2, 0), trialFailed},
		{"music for 40 seconds proves nothing", on().see(playing, 40, 2, 552).see(idle, 60, 2, 0), trialOpen},
		{"stops in the middle of the music", on().see(playing, 40, 2, 552).see(playing, 10, 2, 0), trialFailed},
		{"the transport runs but the device takes no data", on().see(playing, 12, 2, 5), trialFailed},
		{"a short hiccup is no failure", on().see(playing, 6, 2, 552).see(playing, 2, 2, 0).see(playing, 6, 2, 552), trialOpen},
		{"it stutters", on().see(playing, 200, 2, 250).see(idle, 30, 2, 0), trialOpen},
		{"counter unknown: longer", on().see(playing, 126, 2, -1).see(idle, 30, 2, -1), trialOpen},
		{"counter unknown: long enough", on().see(playing, 190, 2, -1).see(idle, 30, 2, -1), trialPassed},
		{"nobody looked for a long time", on().see(playing, 600, 60, 552).see(idle, 30, 2, 0), trialOpen},
		{"the transport cannot start", on().see(silent, 8, 2, 0), trialFailed},
		{"a normal start takes a moment", on().see(silent, 2, 2, 0).see(playing, 2, 2, 552), trialOpen},
		{"the card goes off soon after the switch", on().see(quiet, 10, 2, 0).see(off, 2, 2, 0), trialFailed},
		{"the user disconnected it soon after the switch", on().see(quiet, 10, 2, 0).see(cut, 2, 2, 0), trialEnded},
		{"the device drops while a player wants to play", newTrialRun(false, false).see(silent, 4, 2, 0).see(off, 2, 2, 0), trialFailed},
		{"the user disconnected it while a player waited", newTrialRun(false, false).see(silent, 4, 2, 0).see(cut, 2, 2, 0), trialEnded},
		{"put away without playing", on().see(quiet, 40, 2, 0).see(off, 2, 2, 0), trialEnded},
		{"a short visit without a switch", newTrialRun(false, false).see(quiet, 4, 2, 0).see(off, 2, 2, 0), trialEnded},
		{"loses its music mode without a player", newTrialRun(false, false).see(quiet, 2, 2, 0).see(hung, 10, 2, 0), trialFailed},
		{"on its way out: the music channel ends first", on().see(quiet, 40, 2, 0).see(hung, 2, 2, 0).see(off, 2, 2, 0), trialEnded},
		{"another Bluetooth output took over", on().see(quiet, 10, 2, 0).see(unused, 2, 2, 0), trialEnded},
		{"no answer to the pause, then the connection times out", on().see(playing, 40, 2, 552).see(idle, 16, 2, 0).see(timeout, 2, 2, 0), trialFailed},
		{"the sound service hung since the last look, then the connection timed out", on().see(playing, 126, 2, 552).hang().see(timeout, 20, 20, 0), trialFailed},
		{"it hung for a moment, but the music went on", on().see(playing, 40, 2, 552).hang().see(playing, 4, 2, 552).see(timeout, 2, 2, 0), trialEnded},
		{"out of range long after the music", on().see(playing, 40, 2, 552).see(idle, 60, 2, 0).see(timeout, 2, 2, 0), trialEnded},
		{"out of range in the middle of the music", on().see(playing, 40, 2, 552).see(timeout, 2, 2, 0), trialEnded},
		{"a call is no failure", on().see(call, 60, 2, 0).see(quiet, 2, 2, 0), trialOpen},
	} {
		if c.run.got != c.want {
			t.Errorf("%s: %v (%s), want %v", c.name, c.run.got, c.run.tr.why, c.want)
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
	// the app sends its settings
	if err := (api{}).Set(`{"enabled":false,"preset":"flat","btCodec":"sbc_xq_453"}`); err != nil {
		t.Fatal(err)
	}
	if d := btDeviceRecord(earbuds); len(d.Failed) != 1 {
		t.Errorf("this must not forget a failure: %+v", d)
	}
	// only choosing that very level for this device tries it again
	_ = (api{}).SetBtDeviceCodec(earbuds, "")
	if d := btDeviceRecord(earbuds); len(d.Failed) != 1 {
		t.Errorf("taking the choice back must not forget a failure: %+v", d)
	}
	_ = (api{}).SetBtDeviceCodec(earbuds, "sbc_xq_552")
	if d := btDeviceRecord(earbuds); len(d.Failed) != 0 || d.Codec != "sbc_xq_552" {
		t.Errorf("chosen again: %+v", d)
	}
	// it fails again: back to Standard, and BlueZ has to forget it
	failLevel(earbuds, "sbc_xq_552")
	if d := btDeviceRecord(earbuds); d.Codec != "" || restLevel(d) != "sbc" || len(d.Failed) != 1 || len(d.Proven) != 0 || !d.Forget {
		t.Errorf("failed after a choice: %+v", d)
	}
	// a lower level that works is better than Standard
	passLevel(earbuds, "sbc_xq_453")
	failLevel(earbuds, "sbc_xq_552")
	if d := btDeviceRecord(earbuds); restLevel(d) != "sbc_xq_453" {
		t.Errorf("back to the best level that worked: %+v", d)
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

func TestEqualizerWaitsForTheCorrection(t *testing.T) {
	h := btHold{}
	t0 := time.Unix(1000, 0)
	if !h.wait("bt", true, t0) || !h.wait("bt", true, t0.Add(5*time.Second)) {
		t.Error("the equalizer starts the transport: not while a level is still to be left")
	}
	if h.wait("bt", true, t0.Add(btHoldMax)) {
		t.Error("never wait forever")
	}
	h = btHold{}
	if h.wait("bt", false, t0) {
		t.Error("nothing to leave: load at once")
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
