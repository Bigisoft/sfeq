package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sfeq/internal/hdvoice"
)

func TestWbsDecide(t *testing.T) {
	for _, c := range []struct {
		name         string
		msbc, inCall bool
		codec, last  string
		want         string
	}{
		{"HD voice off, no call, start: send nothing", false, false, "", "", ""},
		{"HD voice off, card event, chip off: nothing", false, false, "", "off", ""},
		{"HD voice off, Bluetooth call: nothing (CVSD only)", false, true, "CVSD", "", ""},
		{"HD voice on, no call, start: nothing", true, false, "", "", ""},
		{"HD voice on, mSBC call", true, true, "mSBC", "", "on"},
		{"HD voice on, CVSD call, unknown chip state", true, true, "CVSD", "", "off"},
		{"HD voice on, CVSD call, chip already off", true, true, "CVSD", "off", ""},
		{"call ended after mSBC: back off", true, false, "", "on", "off"},
		{"HD voice turned off while the chip is on: off", false, false, "", "on", "off"},
		{"codec not known yet: wait", true, true, "", "", "wait"},
	} {
		if got := wbsDecide(c.msbc, c.inCall, c.codec, c.last); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSetWBSStopsAfterTheFirstFailure(t *testing.T) {
	calls := 0
	fail := true
	old := halSend
	halSend = func(string) error {
		calls++
		if fail {
			return errors.New("no passthrough")
		}
		return nil
	}
	defer func() { halSend = old }()
	hd.Lock()
	hd.wbs, hd.failed = "", false
	setWBS("on")
	setWBS("on")
	setWBS("off")
	hd.Unlock()
	if calls != 1 {
		t.Fatalf("want one try after a failure, got %d", calls)
	}
	// a change of the setting tries again
	fail = false
	resetHDFailure()
	hd.Lock()
	setWBS("on")
	got := hd.wbs
	hd.Unlock()
	if calls != 2 || got != "on" {
		t.Fatalf("after a setting change: calls %d, wbs %q", calls, got)
	}
}

const hdStartFile = ".ifexists /etc/pulse/bluez5_discover_custom.pa\n.include /etc/pulse/bluez5_discover_custom.pa\n.else\n" +
	"load-module module-bluez5-discover headset=droid enable_msbc=false\n.endif\n"

// useHDFiles gives the service a phone with this start file, and a helper if
// wanted. chip counts what the audio chip was asked.
func useHDFiles(t *testing.T, startFile string, helper bool) (chip *int) {
	d := t.TempDir()
	useTempSettings(t, settings{HDVoice: true})
	oldFlag, oldSystem, oldDir, oldOld, oldSend, oldRun := hdFlag, hdSystem, hdAskDir, hdOld, halSend, runPactl
	hdFlag, hdSystem, hdAskDir, hdOld = filepath.Join(d, "hd.pa"), filepath.Join(d, "default.pa"), filepath.Join(d, "ask"), filepath.Join(d, "old")
	chip = new(int)
	halSend = func(string) error { *chip++; return nil }
	runPactl = func(...string) (string, error) { return "", nil }
	for _, err := range []error{os.WriteFile(hdSystem, []byte(startFile), 0644), os.Mkdir(hdAskDir, 0755), os.WriteFile(hdOld, nil, 0644)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	stop, done := make(chan bool), make(chan bool)
	go func() {
		defer close(done)
		for helper {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			for name, on := range map[string]bool{hdvoice.On: true, hdvoice.Off: false} {
				if os.Remove(filepath.Join(hdAskDir, name)) == nil {
					_ = hdvoice.Set(on, hdSystem, hdFlag)
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		hdFlag, hdSystem, hdAskDir, hdOld, halSend, runPactl = oldFlag, oldSystem, oldDir, oldOld, oldSend, oldRun
		hdMissing.Store(false)
	})
	return chip
}

// No path with a user's name: the start file decides, whoever uses the phone.
func TestHDVoiceOnAndOff(t *testing.T) {
	chip := useHDFiles(t, hdStartFile, true)
	applyHDFlag()
	b, err := os.ReadFile(hdFlag)
	if err != nil || !strings.Contains(string(b), "load-module module-bluez5-discover headset=droid enable_msbc=true") || hdMissing.Load() {
		t.Fatalf("not switched on: %v %q", err, b)
	}
	if _, err := os.Stat(hdOld); err == nil {
		t.Error("the file of the version before stays")
	}
	applyHDFlag()
	if *chip != 1 {
		t.Errorf("the chip was asked %d times", *chip)
	}
	mu.Lock()
	cur.HDVoice = false
	mu.Unlock()
	applyHDFlag()
	if _, err := os.Stat(hdFlag); err == nil {
		t.Error("not switched off")
	}
}

func TestHDVoiceNotOnThisPhone(t *testing.T) {
	chip := useHDFiles(t, "load-module module-bluez5-discover headset=droid\n", true)
	applyHDFlag()
	if _, err := os.Stat(hdFlag); err == nil || !hdMissing.Load() || *chip != 0 {
		t.Errorf("a start file without the option: missing %v, chip asked %d times", hdMissing.Load(), *chip)
	}
	if l, _ := os.ReadDir(hdAskDir); len(l) != 0 {
		t.Errorf("asked the helper: %v", l)
	}
}

func TestHDState(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	var none time.Time
	for _, c := range []struct {
		name             string
		msbc             bool
		file, sound      time.Time
		pending, missing bool
	}{
		{"off", false, none, at(100), false, false},
		{"switched on just now", false, at(200), at(100), true, false},
		{"in use", true, at(200), at(300), false, false},
		{"switched off just now", true, none, at(300), true, false},
		{"there at the start, but without effect: not \"restart the phone\" for ever", false, at(200), at(300), false, true},
		{"start not known", false, at(200), none, true, false},
	} {
		if p, m := hdState(c.msbc, c.file, c.sound); p != c.pending || m != c.missing {
			t.Errorf("%s: pending %v, missing %v", c.name, p, m)
		}
	}
}

func TestOffersMSBC(t *testing.T) {
	mod := func(arg string) string {
		return "Module #10\n\tName: module-null-source\n\tArgument: source_name=source.null\nModule #11\n\tName: module-bluez5-discover\n\tArgument: " + arg + "\n\tUsage counter: n/a\n"
	}
	if !offersMSBC(mod("headset=droid enable_msbc=true")) || offersMSBC(mod("headset=droid enable_msbc=false")) || offersMSBC("") {
		t.Error("read wrong")
	}
}
