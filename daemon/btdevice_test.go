package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useTempSettings points the settings and bands files to a temporary
// folder and starts from s.
func useTempSettings(t *testing.T, s settings) {
	d := t.TempDir()
	oldS, oldB := settingsPath, bandsPath
	settingsPath, bandsPath = filepath.Join(d, "settings.json"), filepath.Join(d, "bands")
	mu.Lock()
	oldCur := cur
	cur = s
	mu.Unlock()
	t.Cleanup(func() {
		settingsPath, bandsPath = oldS, oldB
		mu.Lock()
		cur = oldCur
		mu.Unlock()
	})
}

func savedSettings(t *testing.T) settings {
	b, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var s settings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

const soundcore = "00:11:22:AA:BB:CC"

func TestSetKeepsBtDevices(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat", BtCodec: "sbc_xq_453", BtDevices: map[string]btDevice{
		soundcore: {Name: "SoundCore 2", Codec: "sbc", Refused: []string{"sbc_xq_552"}, Told: true}}})
	// the app sends its whole settings object, without btDevices
	if err := (api{}).Set(`{"enabled":false,"preset":"rock","btCodec":"sbc_xq_453"}`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []settings{cur, savedSettings(t)} {
		d, ok := s.BtDevices[soundcore]
		if !ok || d.Name != "SoundCore 2" || d.Codec != "sbc" || !d.Told || len(d.Refused) != 1 {
			t.Errorf("device record lost or changed: %+v", s.BtDevices)
		}
		if s.Preset != "rock" {
			t.Errorf("other settings not applied: %+v", s)
		}
	}
}

func TestChangingTheDefaultLevelForgetsRefusals(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat", BtCodec: "sbc_xq_453", BtDevices: map[string]btDevice{
		soundcore: {Name: "SoundCore 2", Codec: "sbc", Refused: []string{"sbc_xq_552"}, Told: true}}})
	if err := (api{}).Set(`{"enabled":false,"preset":"flat","btCodec":"sbc_xq_552"}`); err != nil {
		t.Fatal(err)
	}
	d := savedSettings(t).BtDevices[soundcore]
	if len(d.Refused) != 0 || d.Codec != "sbc" || !d.Told {
		t.Errorf("want refusals cleared and the rest kept: %+v", d)
	}
}

func TestSetBtDeviceCodec(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat", BtDevices: map[string]btDevice{
		soundcore: {Name: "SoundCore 2", Refused: []string{"sbc_xq_552"}, Told: true}}})
	if err := (api{}).SetBtDeviceCodec("00:11:22:aa:bb:cc", "sbc"); err != nil {
		t.Fatal(err)
	}
	d := savedSettings(t).BtDevices[soundcore]
	if d.Codec != "sbc" || d.Name != "SoundCore 2" || !d.Told || len(d.Refused) != 0 {
		t.Errorf("record: %+v", d)
	}
	if err := (api{}).SetBtDeviceCodec(soundcore, ""); err != nil {
		t.Fatal(err)
	}
	if d := savedSettings(t).BtDevices[soundcore]; d.Codec != "" || d.Name != "SoundCore 2" {
		t.Errorf("back to the default: %+v", d)
	}
	for _, bad := range [][2]string{{"00:11:22:AA:BB", "sbc"}, {"nonsense", "sbc"}, {soundcore, "aptx"}} {
		if err := (api{}).SetBtDeviceCodec(bad[0], bad[1]); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestResetBtDeviceTriesOnlyForThatDevice(t *testing.T) {
	btc.Lock()
	btc.tried = map[string]bool{soundcore + "/sbc_xq_552": true, "00:11:22:AA:BB:DD/sbc_xq_552": true}
	btc.Unlock()
	resetBtDeviceTries(soundcore)
	btc.Lock()
	defer btc.Unlock()
	if btc.tried[soundcore+"/sbc_xq_552"] || !btc.tried["00:11:22:AA:BB:DD/sbc_xq_552"] {
		t.Errorf("tries: %v", btc.tried)
	}
}

func TestQVariantString(t *testing.T) {
	// QDataStream of a QVariant holding the QString "ab": type 10, not
	// null, byte length 4, UTF-16 big endian
	want := []byte{0, 0, 0, 10, 0, 0, 0, 0, 4, 0, 'a', 0, 'b'}
	if got := qvariantString("ab"); !bytes.Equal(got, want) {
		t.Errorf("% x, want % x", got, want)
	}
}

func TestRemoteAction(t *testing.T) {
	a := remoteAction("org.sfeq", "/org/sfeq", "org.sfeq", "SetBtDeviceCodec", soundcore, "sbc")
	f := strings.Fields(a)
	if len(f) != 6 || strings.Join(f[:4], " ") != "org.sfeq /org/sfeq org.sfeq SetBtDeviceCodec" {
		t.Fatalf("action: %q", a)
	}
	for i, want := range []string{soundcore, "sbc"} {
		b, err := base64.StdEncoding.DecodeString(f[4+i])
		if err != nil || !bytes.Equal(b, qvariantString(want)) {
			t.Errorf("argument %d: %q", i, f[4+i])
		}
	}
}
