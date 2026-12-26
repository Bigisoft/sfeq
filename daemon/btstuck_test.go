package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCardOn(t *testing.T) {
	const card = "bluez_card.AA_BB_CC_DD_EE_FF"
	sink := "Sink #7\n\tName: bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink\n"
	for _, c := range []struct {
		why    string
		active string // the profile the card says it has
		bus    bool   // opening the music channel works
		has    bool   // it has its sink
		ok     bool
		want   string
	}{
		{"off, all is well", "off", true, false, true, "a2dp_sink"},
		{"off, nothing gets through", "off", false, false, false, "a2dp_sink"},
		// a failed switch left it "on" without a sink: set-card-profile does nothing then
		{"on without a sink, well", "a2dp_sink", true, false, true, "a2dp_sink off a2dp_sink"},
		{"on without a sink, nothing gets through", "a2dp_sink", false, false, false, "a2dp_sink off a2dp_sink"},
		{"on with its sink", "a2dp_sink", true, true, true, "a2dp_sink"},
	} {
		var did []string
		_, err := cardOn(func(a ...string) (string, error) {
			if a[0] == "list" {
				if c.has {
					return sink, nil
				}
				return "", nil
			}
			did = append(did, a[2])
			switch {
			case a[2] == c.active:
			case a[2] == "off":
				c.active, c.has = "off", false
			case !c.bus:
				return "", errors.New("Input/output error")
			default:
				c.active, c.has = a[2], true
			}
			return "", nil
		}, card)
		if (err == nil) != c.ok || strings.Join(did, " ") != c.want {
			t.Errorf("%s: %v, did %v", c.why, err, did)
		}
	}
}

func resetRecovery(t *testing.T) {
	settingsPath = t.TempDir() + "/settings.json"
	old := cur
	clean := func() {
		recovery.run, recovery.before, recovery.doubts, recovery.cooled = nil, nil, nil, nil
		recovery.stuck, recovery.probed, recovery.unheard = nil, nil, nil
	}
	clean()
	t.Cleanup(func() { cur = old; clean(); soundCalls.forget() })
}

// The sound service is stuck: the level the user chose is not to blame,
// whether it ever worked or not.
func TestStuckTakesFailuresBack(t *testing.T) {
	const top, high = "sbc_xq_552", "sbc_xq_453"
	soundCalls.path = t.TempDir() + "/run"
	for _, was := range []btDevice{
		{Codec: high},
		{Codec: high, Proven: []string{high}, Excused: high},
		{Codec: top, Proven: []string{high, top}, Failed: []string{}},
	} {
		resetRecovery(t)
		soundCalls.begin(time.Unix(100, 0), 450)
		cur = settings{BtDevices: map[string]btDevice{earbuds: was}}
		levelFailed("card", earbuds, "Buds", was.Codec, "test")
		if d := btDeviceRecord(earbuds); !slices.Contains(d.Failed, was.Codec) || d.Codec != "" {
			t.Fatalf("recorded: %+v", d)
		}
		if len(recovery.doubts[earbuds]) != 1 {
			t.Errorf("%+v: the user is not told before it is clear", was)
		}
		if told, ok := markStuck(earbuds, 100, true, time.Now()); told || !ok {
			t.Errorf("told %v, ok %v", told, ok)
		}
		d := btDeviceRecord(earbuds)
		if d.Codec != was.Codec || !slices.Equal(d.Proven, was.Proven) || len(d.Failed) != 0 || d.Excused != was.Excused {
			t.Errorf("as before %+v, got %+v", was, d)
		}
		if recovering(earbuds) {
			t.Error("the recovery is over")
		}
		if told, _ := markStuck(earbuds, 100, false, time.Now()); !told {
			t.Error("the user was told in this run")
		}
	}
	// the user chose a level meanwhile: that stands
	resetRecovery(t)
	startRecover(earbuds, "Buds")
	stopRecover(earbuds)
	if _, ok := markStuck(earbuds, 100, true, time.Now()); ok || recovery.stuck[earbuds] != 0 {
		t.Error("nothing to mark")
	}
}

// A level that never worked stays failed when only Standard did not start.
func TestUntriedLevelIsNotExcused(t *testing.T) {
	resetRecovery(t)
	cur = settings{BtDevices: map[string]btDevice{earbuds: {Failed: []string{"sbc_xq_453"}}}}
	tell := judgeDoubts(earbuds, []doubt{{level: "sbc_xq_453", back: "sbc", isNew: true, own: true}}, true)
	if d := btDeviceRecord(earbuds); tell == nil || len(d.Failed) != 1 || len(d.Proven) != 0 {
		t.Errorf("%+v %+v", tell, d)
	}
}

func TestToProbe(t *testing.T) {
	resetRecovery(t)
	l, t0 := btLink{addr: earbuds, connected: true, music: true, noOut: true}, time.Unix(1000, 0)
	at := func(s int) int { return len(toProbe([]btLink{l}, t0.Add(time.Duration(s)*time.Second))) }
	if at(0) != 0 || at(10) != 1 || at(20) != 0 {
		t.Error("after a while, once per connection")
	}
	l.connected = false
	at(30)
	l.connected = true
	if at(40) != 0 || at(50) != 1 {
		t.Error("connected again: once more")
	}
	l.connected = false
	at(60)
	l.connected = true
	at(70)
	startRecover(earbuds, "Buds")
	if at(80) != 0 {
		t.Error("a recovery looks after it")
	}
}
