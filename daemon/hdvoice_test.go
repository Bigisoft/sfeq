package main

import (
	"errors"
	"testing"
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
