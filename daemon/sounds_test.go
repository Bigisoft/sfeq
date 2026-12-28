package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const buds2 = "00:11:22:DD:EE:FF" // invented, like the other one

func readBands(t *testing.T, path string) []float32 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v []float32
	for i := 0; i+4 <= len(b); i += 4 {
		v = append(v, math.Float32frombits(binary.LittleEndian.Uint32(b[i:])))
	}
	return v
}

func rock() settings {
	s := settings{Enabled: true, Preset: "rock", Preamp: -3, Bass: 40, Enhancer: "music", NoBtProtect: true,
		Custom:    &[nBands]float64{1, 2},
		BtDevices: map[string]btDevice{soundcore: {Name: "SoundCore 2"}}}
	s.Gains[0] = 5
	return s
}

func apiState(t *testing.T) map[string]any {
	t.Helper()
	b, err := json.Marshal(outputStates(cur, outs, nil))
	if err != nil {
		t.Fatal(err)
	}
	var l []map[string]any
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	res := map[string]any{}
	for _, o := range l {
		res[o["key"].(string)] = o
	}
	return res
}

func TestUpdateKeepsTheSoundEverywhere(t *testing.T) {
	useTempSettings(t, rock())
	want := rock().sound()
	if got := cur.Sounds[soundcore]; !reflect.DeepEqual(got, want) {
		t.Errorf("Bluetooth device: %+v, want %+v", got, want)
	}
	want.NoBtProtect = false
	for _, k := range []string{outSpeaker, outWired} {
		if got := cur.Sounds[k]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", k, got, want)
		}
	}
	if migrateSounds(&cur) {
		t.Error("migrated twice")
	}
}

func TestEachOutputKeepsItsOwn(t *testing.T) {
	useTempSettings(t, rock())
	setOutputs(outputs{phone: outSpeaker, active: soundcore, bt: map[string]int{soundcore: 1}}, false)
	if e := (api{}).Set(`{"enabled":true,"output":"` + soundcore + `","preset":"bass","gains":[9,0,0,0,0,0,0,0,0,0]}`); e != nil {
		t.Fatal(e)
	}
	main, bt := readBands(t, bandsPath), readBands(t, slotPath(1))
	if len(main) != 19 || main[2] != 5 || main[15] != 1 || main[16] != 0 || main[18] != 1 {
		t.Errorf("the phone's file must hold the speaker's sound while Bluetooth plays: %v", main)
	}
	if len(bt) != 19 || bt[2] != 9 || bt[15] != 0 || bt[16] != 1 || bt[18] < 3 {
		t.Errorf("Bluetooth file: %v", bt)
	}
	// an edit that arrives after the output changed belongs to the old one
	setOutputs(outputs{phone: outSpeaker, active: outSpeaker}, false)
	if cur.Preset != "rock" {
		t.Errorf("the speaker plays %q", cur.Preset)
	}
	if e := (api{}).Set(`{"enabled":true,"output":"` + soundcore + `","preset":"late"}`); e != nil {
		t.Fatal(e)
	}
	if cur.Preset != "rock" || cur.Sounds[soundcore].Preset != "late" || cur.Sounds[outSpeaker].Preset != "rock" {
		t.Errorf("a late edit landed on another output: %+v", cur.Sounds)
	}
	// an app from before this version names no output
	if e := (api{}).Set(`{"enabled":true,"preset":"flat"}`); e != nil {
		t.Fatal(e)
	}
	if cur.Sounds[outSpeaker].Preset != "flat" || cur.Sounds[soundcore].Preset != "late" {
		t.Errorf("without an output: %+v", cur.Sounds)
	}
	if s := savedSettings(t); s.Preset != "flat" || s.Sounds[soundcore].Preset != "late" {
		t.Errorf("saved: %+v", s)
	}
}

func TestNewDevice(t *testing.T) {
	useTempSettings(t, rock())
	setOutputs(outputs{phone: outSpeaker, active: buds2, bt: map[string]int{buds2: btNoEq}}, false)
	n := cur.Sounds[buds2]
	if n.Preset != "rock" || n.Bass != 40 {
		t.Errorf("starts with the sound in use: %+v", n)
	}
	if n.NoBtProtect || !cur.Sounds[soundcore].NoBtProtect {
		t.Error("a new device starts protected, the others stay as they are")
	}
	if savedSettings(t).Sounds[buds2].Preset != "rock" {
		t.Error("not saved")
	}
	if e := (api{}).ForgetSound(buds2); e == nil {
		t.Error("forgot a connected device")
	}
	setOutputs(outputs{phone: outSpeaker, active: outSpeaker}, false)
	for _, k := range []string{outSpeaker, outWired, "nothing"} {
		if e := (api{}).ForgetSound(k); e == nil {
			t.Errorf("forgot %s", k)
		}
	}
	if e := (api{}).ForgetSound(soundcore); e != nil {
		t.Fatal(e)
	}
	if _, ok := cur.Sounds[soundcore]; ok || cur.BtDevices[soundcore].Name == "" {
		t.Error("only the sound is forgotten, not what was learned about the device")
	}
	if e := (api{}).Set(`{"output":"` + soundcore + `","preset":"late"}`); e != nil {
		t.Fatal(e)
	}
	if _, ok := cur.Sounds[soundcore]; ok || cur.Preset != "rock" {
		t.Error("an edit for a forgotten device must go nowhere")
	}
}

func TestSetSound(t *testing.T) {
	useTempSettings(t, rock())
	if e := (api{}).SetSound(soundcore, `{"preset":"voice","preamp":99,"noBtProtect":false}`); e != nil {
		t.Fatal(e)
	}
	n := cur.Sounds[soundcore]
	if n.Preset != "voice" || n.Preamp != 12 || n.Gains[0] != 5 || n.NoBtProtect || n.Custom == nil || n.Custom[1] != 2 {
		t.Errorf("got %+v", n)
	}
	if cur.Preset != "rock" {
		t.Error("the output in use changed")
	}
	if e := (api{}).SetSound(soundcore, `{"custom":[7]}`); e != nil || cur.Sounds[outSpeaker].Custom[0] != 1 {
		t.Error("the outputs share a curve")
	}
	if e := (api{}).SetSound(outSpeaker, `{"preset":"flat"}`); e != nil || cur.Preset != "flat" {
		t.Error("the output in use: the sound at the top follows")
	}
	if (api{}).SetSound(buds2, `{}`) == nil || (api{}).SetSound(soundcore, `x`) == nil {
		t.Error("unknown output or bad JSON taken")
	}
}

func TestSharedFileOfAnOlderEqualizer(t *testing.T) {
	useTempSettings(t, rock())
	if e := (api{}).SetSound(soundcore, `{"gains":[9],"noBtProtect":false}`); e != nil {
		t.Fatal(e)
	}
	setOutputs(outputs{phone: outSpeaker, active: soundcore, bt: map[string]int{soundcore: btShared}}, false)
	if v := readBands(t, bandsPath); v[2] != 9 || v[15] != 0 || v[16] != 1 {
		t.Errorf("an equalizer without its own file: %v", v)
	}
	// nothing plays through an equalizer on it yet: the phone's
	setOutputs(outputs{phone: outWired, active: soundcore, bt: map[string]int{soundcore: btNoEq}}, false)
	if v := readBands(t, bandsPath); v[2] != 5 || v[15] != 0 || v[16] != 0 || v[18] != 2 {
		t.Errorf("the phone's: %v", v)
	}
}

func TestSlotIsReadyBeforeTheEqualizer(t *testing.T) {
	useTempSettings(t, rock())
	setOutputs(outputs{phone: outSpeaker, active: soundcore, bt: map[string]int{soundcore: 1}}, false)
	if e := (api{}).SetSound(soundcore, `{"gains":[9]}`); e != nil {
		t.Fatal(e)
	}
	// the first device just went and the next one gets its slot
	if err := prepareSlot(1, buds2); err != nil {
		t.Fatal(err)
	}
	if err := writeSounds(); err != nil {
		t.Fatal(err)
	}
	if v := readBands(t, slotPath(1)); v[18] != outputNumber(buds2) || v[16] != 1 {
		t.Errorf("slot: %v", v)
	}
	dropSlots()
	if _, err := os.Stat(slotPath(1)); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the slot file is still there")
	}
}

func TestProtectionForAnOlderVersion(t *testing.T) {
	s := rock()
	migrateSounds(&s)
	if !forOlder(s).NoBtProtect {
		t.Error("off for all")
	}
	s.Sounds = withSound(s.Sounds, buds2, sound{})
	if forOlder(s).NoBtProtect {
		t.Error("one device is protected: stay safe")
	}
}

const btSinks = `Sink #1
	Name: sink.primary_output
	Active Port: output-wired_headset
Sink #2
	Name: sink.sfeq
		device.ladspa.label = "sfeq"
Sink #5
	Name: bluez_sink.00_11_22_AA_BB_CC.a2dp_sink
Sink #6
	Name: sink.sfeq_bt_00_11_22_AA_BB_CC
		device.ladspa.label = "sfeq"
Sink #7
	Name: sink.sfeq_bt_00_11_22_AA_BB_CC_r12ab
		device.ladspa.label = "sfeq_bt2"
Sink #8
	Name: bluez_sink.00_11_22_DD_EE_FF.a2dp_sink
`

func TestReadOutputs(t *testing.T) {
	sk := parseSinks(btSinks)
	if got, want := btOutputs(sk, nil), (map[string]int{soundcore: 2, buds2: btNoEq}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// left out after a stall: the older one that shares the file plays
	if got := btOutputs(sk, map[string]bool{btPrefix + "00_11_22_AA_BB_CC_r12ab": true})[soundcore]; got != btShared {
		t.Errorf("with the new one left out: %d", got)
	}
	// two devices in one pass
	first := []sinkInfo{{name: "bluez_sink.00_11_22_AA_BB_CC.a2dp_sink"}, {name: "bluez_sink.00_11_22_DD_EE_FF.a2dp_sink"}}
	a := freeSlot(first, soundcore)
	if b := freeSlot(withLoaded(first, btPrefix+"00_11_22_AA_BB_CC", a), buds2); a != 1 || b != 2 {
		t.Errorf("two devices got slots %d and %d", a, b)
	}
	if n := freeSlot(sk, soundcore); n != 2 {
		t.Errorf("the device has slot 2 already, got %d", n)
	}
	if n := freeSlot(sk, buds2); n != 1 {
		t.Errorf("free slot: %d", n)
	}
	var full []sinkInfo
	for _, c := range "12345678" {
		full = append(full, sinkInfo{name: btPrefix + "x" + string(c), label: slotLabel + string(c)})
	}
	if n := freeSlot(full, buds2); n != 0 {
		t.Errorf("all taken: %d", n)
	}
	if k := phoneKey(btSinks, "sink.other"); k != outWired {
		t.Errorf("port: %s", k)
	}
	if k := phoneKey(strings.ReplaceAll(btSinks, "wired_headset", "speaker"), ""); k != outSpeaker {
		t.Errorf("port: %s", k)
	}
	if k := phoneKey(strings.ReplaceAll(btSinks, "wired_headset", "speaker+wired_headphone"), ""); k != outSpeaker {
		t.Errorf("the speaker plays too: %s", k)
	}
	if k := phoneKey("", "sink.x"); k != outSpeaker {
		t.Errorf("unknown counts as speaker: %s", k)
	}
	media := map[string]string{"policy.group": "player"}
	ins := []input{{sink: "7", props: media}, {sink: "8", corked: true, props: media},
		{sink: "8", props: map[string]string{"policy.group": "internal", "media.name": eqStreamName}}}
	if p := playingOn(sk, ins); !reflect.DeepEqual(p, map[string]bool{soundcore: true}) {
		t.Errorf("playing: %v", p)
	}
}

func TestPickActive(t *testing.T) {
	two := map[string]int{soundcore: 1, buds2: 2}
	on := func(k ...string) map[string]bool {
		m := map[string]bool{}
		for _, x := range k {
			m[x] = true
		}
		return m
	}
	for _, c := range []struct {
		bt               map[string]int
		playing          map[string]bool
		was, shown, want string
	}{
		{nil, nil, soundcore, "", outWired},
		{map[string]int{buds2: 1}, nil, outSpeaker, "", buds2},
		{two, on(buds2), soundcore, soundcore, buds2},
		{two, on(buds2, soundcore), buds2, soundcore, buds2},
		{two, nil, buds2, soundcore, buds2},
		{two, nil, outSpeaker, buds2, buds2},
		{two, nil, outSpeaker, "", soundcore},
	} {
		if got := pickActive(outWired, c.bt, c.playing, c.was, c.shown); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func TestOutputsInState(t *testing.T) {
	useTempSettings(t, rock())
	setOutputs(outputs{phone: outWired, active: soundcore, bt: map[string]int{soundcore: 1}}, false)
	st := apiState(t)
	bt := st[soundcore].(map[string]any)
	if len(st) != 3 || bt["name"] != "SoundCore 2" || bt["kind"] != "bluetooth" || bt["connected"] != true || bt["preset"] != "rock" {
		t.Errorf("state: %v", st)
	}
	b, _ := json.Marshal(outputStates(cur, outs, nil))
	masked, names := maskStateNames(string(b))
	masked = maskDiag(masked)
	if len(names) == 0 || strings.Contains(masked, "SoundCore") || strings.Contains(masked, "BB:CC") {
		t.Errorf("the diagnostic report would carry: %s", masked)
	}
}

func TestSpeakerFlagWhileUnknown(t *testing.T) {
	useTempSettings(t, rock())
	setOutputs(outputs{phone: outWired, active: outWired}, false)
	if err := writeSpeakerFlag(); err != nil {
		t.Fatal(err)
	}
	if v := readBands(t, bandsPath); v[15] != 1 {
		t.Errorf("not protected: %v", v)
	}
	setOutputs(outputs{phone: outWired, active: outWired}, true) // still wired
	if v := readBands(t, bandsPath); v[15] != 0 {
		t.Errorf("wired headphones stay filtered: %v", v)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Why music came back to the speaker: the device went, or only its output.
func TestWhatBecameOfADevice(t *testing.T) {
	useTempSettings(t, rock())
	old := tellGone
	t.Cleanup(func() { tellGone = old })
	var told []string
	tellGone = func(k string, came, now time.Time) {
		if came.IsZero() || now.Before(came) {
			t.Errorf("%v, %v", came, now)
		}
		told = append(told, k)
	}
	both := outputs{phone: outSpeaker, active: soundcore, bt: map[string]int{soundcore: 1, buds2: 2}}
	setOutputs(both, false)
	setOutputs(outputs{phone: outWired, active: soundcore, bt: map[string]int{soundcore: 2, buds2: btNoEq}}, false)
	if told != nil {
		t.Errorf("both are there: %v", told)
	}
	setOutputs(outputs{phone: outSpeaker, active: soundcore, bt: map[string]int{soundcore: 1}}, false)
	setOutputs(outputs{phone: outSpeaker, active: outSpeaker}, false)
	if !slices.Equal(told, []string{buds2, soundcore}) {
		t.Error(told)
	}
	for _, c := range []struct {
		info   btDeviceInfo
		err    error
		reason string
		want   string
	}{
		{btDeviceInfo{}, nil, "org.bluez.Reason.Remote", "not connected, music channel none, the connection ended: Remote"},
		{btDeviceInfo{connected: true}, nil, "", "connected, music channel none"},
		{btDeviceInfo{connected: true, transport: "idle"}, nil, "", "connected, music channel idle"},
		{btDeviceInfo{Name: "Test Buds"}, errors.New("BlueZ does not know " + buds2), "", "BlueZ does not say more"},
	} {
		if got := goneText(1400*time.Millisecond, c.info, c.err, c.reason); got != "the output of a Bluetooth device is gone after 1s; "+c.want {
			t.Error(got)
		}
	}
}
