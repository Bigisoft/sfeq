package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestBtLinks(t *testing.T) {
	sinkUUIDs := v([]string{"0000111e-0000-1000-8000-00805f9b34fb", "0000110B-0000-1000-8000-00805F9B34FB"})
	o := objs{
		"/org/bluez/hci0": {"org.bluez.Adapter1": {"Powered": v(true)}},
		testDev: {"org.bluez.Device1": {"Address": v("00:11:22:AA:BB:CC"), "Alias": v("Buds"),
			"Connected": v(true), "Adapter": v(dbus.ObjectPath("/org/bluez/hci0")), "UUIDs": sinkUUIDs}},
		// a phone: it sends music, it does not play ours
		"/org/bluez/hci0/dev_00_11_22_AA_BB_DD": {"org.bluez.Device1": {"Address": v("00:11:22:AA:BB:DD"),
			"Connected": v(true), "UUIDs": v([]string{"0000110a-0000-1000-8000-00805f9b34fb"})}},
	}
	one := func() btLink {
		l := btLinks(o)
		if len(l) != 1 {
			t.Fatalf("only devices that play music: %+v", l)
		}
		return l[0]
	}
	if l := one(); !l.connected || !l.powered || l.music || l.high || l.name != "Buds" || l.addr != "00:11:22:AA:BB:CC" {
		t.Errorf("connected without a music channel: %+v", l)
	}
	transport := func(conf ...byte) {
		o[testDev+"/sep1/fd0"] = map[string]map[string]dbus.Variant{"org.bluez.MediaTransport1": {
			"Device": v(dbus.ObjectPath(testDev)), "Codec": v(byte(0)),
			"UUID": v("0000110a-0000-1000-8000-00805f9b34fb"), "Configuration": v(conf)}}
	}
	transport(0x21, 0x15, 0x02, 0x35)
	if l := one(); !l.music || l.high {
		t.Errorf("at Standard: %+v", l)
	}
	transport(0x24, 0x15, 0x02, 0x2f)
	if l := one(); !l.music || !l.high {
		t.Errorf("at a higher level: %+v", l)
	}
}

// what BlueZ and the sound service say
var (
	lost      = recoverView{known: true, powered: true, connected: true}
	unlinked  = recoverView{known: true, powered: true}
	atXQ      = recoverView{known: true, powered: true, connected: true, music: true, high: true}
	fine      = recoverView{known: true, powered: true, connected: true, music: true}
	cardIsOff = recoverView{known: true, powered: true, connected: true, music: true, cardOff: true}
)

// playRecover looks every 2 seconds; world gives the view after n actions.
func playRecover(world func(done []recoverAct, s int) recoverView) (acts []recoverAct, end int) {
	t0 := time.Unix(1000, 0)
	r := newRecover("Buds", t0)
	for s := 0; s < 600; s += 2 {
		switch a := r.next(world(acts, s), t0.Add(time.Duration(s)*time.Second)); a {
		case recoverWait:
		case recoverDone, recoverStop, recoverGiveUp:
			return append(acts, a), s
		default:
			acts = append(acts, a)
		}
	}
	return acts, -1
}

func TestRecover(t *testing.T) {
	has := func(d []recoverAct, a recoverAct) bool { return slices.Contains(d, a) }
	for _, c := range []struct {
		name  string
		world func(done []recoverAct, s int) recoverView
		want  []recoverAct
	}{
		{"back by itself", func(_ []recoverAct, s int) recoverView {
			if s < 4 {
				return lost
			}
			return fine
		}, []recoverAct{recoverDone}},
		{"the music channel alone is enough", func(d []recoverAct, _ int) recoverView {
			if has(d, recoverProfile) {
				return fine
			}
			return lost
		}, []recoverAct{recoverProfile, recoverDone}},
		{"a full reconnect as the last resort", func(d []recoverAct, _ int) recoverView {
			switch {
			case has(d, recoverConnect):
				return fine
			case has(d, recoverDisconnect):
				return unlinked
			}
			return lost
		}, []recoverAct{recoverProfile, recoverDisconnect, recoverConnect, recoverDone}},
		{"never answers again: bounded", func(d []recoverAct, _ int) recoverView {
			if has(d, recoverDisconnect) {
				return unlinked
			}
			return lost
		}, []recoverAct{recoverProfile, recoverDisconnect, recoverConnect, recoverConnect, recoverGiveUp}},
		{"connected again but still no music", func(d []recoverAct, _ int) recoverView {
			return lost
		}, []recoverAct{recoverProfile, recoverDisconnect, recoverConnect, recoverGiveUp}},
		{"hangs at the failed level: the channel exists, so reconnect", func(d []recoverAct, _ int) recoverView {
			if has(d, recoverConnect) {
				return fine
			}
			return atXQ
		}, []recoverAct{recoverDisconnect, recoverConnect, recoverDone}},
		{"the user disconnected it", func(_ []recoverAct, s int) recoverView {
			if s < 3 {
				return lost
			}
			return unlinked
		}, []recoverAct{recoverStop}},
		{"the user disconnected it after our reconnect", func(d []recoverAct, s int) recoverView {
			switch {
			case has(d, recoverConnect) && s > 40:
				return unlinked
			case has(d, recoverConnect):
				return lost
			case has(d, recoverDisconnect):
				return unlinked
			}
			return lost
		}, []recoverAct{recoverProfile, recoverDisconnect, recoverConnect, recoverStop}},
		{"Bluetooth switched off", func(_ []recoverAct, _ int) recoverView { return recoverView{known: true} }, []recoverAct{recoverStop}},
		{"the device was removed", func(_ []recoverAct, _ int) recoverView { return recoverView{} }, []recoverAct{recoverStop}},
		{"the card stays off", func(d []recoverAct, _ int) recoverView {
			if has(d, recoverCard) {
				return fine
			}
			return cardIsOff
		}, []recoverAct{recoverCard, recoverDone}},
		{"the card cannot be switched on: tried once", func(_ []recoverAct, _ int) recoverView { return cardIsOff }, []recoverAct{recoverCard, recoverDone}},
	} {
		if got, _ := playRecover(c.world); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRecoverWaitsForACall(t *testing.T) {
	acts, _ := playRecover(func(d []recoverAct, s int) recoverView {
		w := lost
		w.call = s < 100
		if s < 100 && len(d) > 0 {
			t.Fatalf("nothing may happen during a call: %v", d)
		}
		if slices.Contains(d, recoverProfile) {
			return fine
		}
		return w
	})
	if !slices.Equal(acts, []recoverAct{recoverProfile, recoverDone}) {
		t.Errorf("after the call: %v", acts)
	}
}

func TestNoMusicList(t *testing.T) {
	n, t0 := noMusic{}, time.Unix(1000, 0)
	buds, box := btLink{addr: earbuds, name: "Buds", connected: true}, btLink{addr: soundcore, name: "Box", connected: true, music: true}
	at := func(s int, l ...btLink) []string { return n.look(l, t0.Add(time.Duration(s)*time.Second)) }
	if got := at(0, buds, box); len(got) != 0 {
		t.Errorf("the music channel may take a moment after connecting: %v", got)
	}
	if got := at(12, buds, box); !slices.Equal(got, []string{earbuds}) {
		t.Errorf("connected without a music channel: %v", got)
	}
	buds.music = true
	if got := at(14, buds, box); len(got) != 0 {
		t.Errorf("it is back: %v", got)
	}
	buds.music = false
	if got := at(16, buds, box); len(got) != 0 {
		t.Errorf("counts anew: %v", got)
	}
}

func TestQuickFix(t *testing.T) {
	failed := btDevice{Codec: "sbc", Failed: []string{"sbc_xq_552"}}
	for _, c := range []struct {
		name   string
		rec    btDevice
		codecs []string // what get-codec answers, the last one stays
		errs   int      // so many switches fail
		want   []string // the switches
		fixed  bool
	}{
		{"BlueZ opened the failed level: at once", failed, []string{"sbc_xq_552"}, 0, []string{"sbc"}, true},
		{"not ready at the first look", failed, []string{"", "", "sbc_xq_552"}, 0, []string{"sbc"}, true},
		{"a switch that comes too early is repeated", failed, []string{"sbc_xq_552"}, 1, []string{"sbc", "sbc"}, true},
		{"at Standard: nothing to do", failed, []string{"sbc"}, 0, nil, false},
		{"another codec: leave it alone", failed, []string{"aptx"}, 0, nil, false},
		{"back to the level the user chose since", btDevice{Codec: "sbc_xq_453", Failed: []string{"sbc_xq_552"}}, []string{"sbc_xq_552"}, 0, []string{"sbc_xq_453"}, true},
		{"never failed: no hurry", btDevice{Codec: "sbc"}, []string{"sbc_xq_552"}, 0, nil, false},
	} {
		var got []string
		now, n, errs := time.Unix(1000, 0), 0, c.errs
		fixed := quickFix(fixOps{
			codec: func() string {
				x := c.codecs[min(n, len(c.codecs)-1)]
				n++
				return x
			},
			switchTo: func(l string) error {
				got = append(got, l)
				if errs--; errs >= 0 {
					return errors.New("busy")
				}
				return nil
			},
			now:   func() time.Time { return now },
			sleep: func(d time.Duration) { now = now.Add(d) },
		}, c.rec)
		if fixed != c.fixed || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %v, want %v %v", c.name, fixed, got, c.fixed, c.want)
		}
	}
}

func TestQuickFixGivesUp(t *testing.T) {
	now := time.Unix(1000, 0)
	quickFix(fixOps{codec: func() string { return "sbc_xq_552" },
		switchTo: func(string) error { now = now.Add(5 * time.Second); return errors.New("timeout") },
		now:      func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		btDevice{Codec: "sbc", Failed: []string{"sbc_xq_552"}})
	if now.Sub(time.Unix(1000, 0)) > 6*time.Second {
		t.Error("a sound service that hangs must not hold up everything else")
	}
}
