package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestCardAddr(t *testing.T) {
	for in, want := range map[string]string{
		"bluez_card.00_11_22_AA_bb_CC":   "00:11:22:AA:BB:CC",
		"bluez_card.00_11_22_AA_BB":      "",
		"bluez_card.00_11_22_AA_BB_GG":   "",
		"alsa_card.0":                    "",
		"bluez_card.00_11_22_AA_BB_CC.1": "",
	} {
		if got := cardAddr(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestLevelRates(t *testing.T) {
	for _, c := range []struct {
		name string
		caps [][]byte
		rate byte
		want map[string]int
	}{
		{"takes everything", [][]byte{{0xff, 0xff, 0x02, 0xfa}}, 0x20, map[string]int{"sbc": 328, "sbc_xq_453": 452, "sbc_xq_552": 551}},
		{"at 48 kHz", [][]byte{{0xff, 0xff, 0x02, 0xfa}}, 0x10, map[string]int{"sbc": 345, "sbc_xq_453": 444, "sbc_xq_552": 552}},
		{"bitpool up to 53", [][]byte{{0xff, 0xff, 0x02, 0x35}}, 0x20, map[string]int{"sbc": 328, "sbc_xq_453": 452, "sbc_xq_552": 551}},
		{"bitpool up to 39: the highest level is the same as the lower one", [][]byte{{0xff, 0xff, 0x02, 0x27}}, 0x20, map[string]int{"sbc": 251, "sbc_xq_453": 452}},
		{"no dual channel", [][]byte{{0x31, 0xff, 0x02, 0x35}}, 0x20, map[string]int{"sbc": 328}},
		{"no allocation by loudness", [][]byte{{0xff, 0xfe, 0x02, 0x35}}, 0x20, map[string]int{"sbc": 328}},
		{"no 16 blocks", [][]byte{{0xff, 0xef, 0x02, 0x35}}, 0x20, nil},
		{"no 8 subbands", [][]byte{{0xff, 0xfb, 0x02, 0x35}}, 0x20, nil},
		{"unknown", nil, 0x20, map[string]int{}},
	} {
		var caps []sbcInfo
		for _, b := range c.caps {
			s, ok := parseSBC(b)
			if !ok {
				t.Fatal(c.name)
			}
			caps = append(caps, s)
		}
		got := levelRates(caps, c.rate)
		if c.want == nil {
			if len(got) != 1 || got["sbc"] == 0 {
				t.Errorf("%s: only Standard, got %v", c.name, got)
			}
		} else if !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLevelStates(t *testing.T) {
	all := map[string]int{"sbc": 328, "sbc_xq_453": 452, "sbc_xq_552": 551}
	for _, c := range []struct {
		name  string
		rates map[string]int
		rec   btDevice
		have  string
		noise bool
		want  []btLevel
	}{
		{"new device: only what it need not take is doubtful", all, btDevice{}, "sbc", false,
			[]btLevel{{"sbc", 328, ""}, {"sbc_xq_453", 452, ""}, {"sbc_xq_552", 551, "maybe"}}},
		{"failed stays visible", all, btDevice{Failed: []string{"sbc_xq_552"}, Proven: []string{"sbc_xq_453"}}, "sbc_xq_453", false,
			[]btLevel{{"sbc", 328, ""}, {"sbc_xq_453", 452, "proven"}, {"sbc_xq_552", 551, "failed"}}},
		{"being tested", all, btDevice{Trial: "sbc_xq_552", Refused: []string{"sbc_xq_453"}}, "sbc_xq_552", false,
			[]btLevel{{"sbc", 328, ""}, {"sbc_xq_453", 452, "refused"}, {"sbc_xq_552", 551, "testing"}}},
		{"listed as noise, unless it worked", all, btDevice{Proven: []string{"sbc_xq_552"}}, "sbc", true,
			[]btLevel{{"sbc", 328, ""}, {"sbc_xq_453", 452, "noise"}, {"sbc_xq_552", 551, "proven"}}},
		{"what it takes is unknown: Standard, and what plays", nil, btDevice{}, "sbc_xq_453", false,
			[]btLevel{{"sbc", 0, ""}, {"sbc_xq_453", 0, ""}}},
	} {
		if got := levelStates(c.rates, c.rec, c.have, c.noise); !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestLeaveFor(t *testing.T) {
	both := []string{"sbc_xq_552", "sbc_xq_453"}
	for _, c := range []struct {
		name, have string
		rec        btDevice
		want       string
	}{
		{"nothing failed", "sbc_xq_552", btDevice{}, ""},
		{"another level failed", "sbc_xq_453", btDevice{Failed: both[:1]}, ""},
		{"never to a level that is untried", "sbc_xq_552", btDevice{Failed: both[:1]}, "sbc"},
		{"to the best one that worked", "sbc_xq_552", btDevice{Failed: both[:1], Proven: both[1:]}, "sbc_xq_453"},
		{"never up", "sbc_xq_453", btDevice{Failed: both[1:], Proven: both[:1]}, "sbc"},
		{"the user's Standard comes first", "sbc_xq_552", btDevice{Codec: "sbc", Failed: both[:1], Proven: both[1:]}, "sbc"},
		{"a choice that is untried does not", "sbc_xq_552", btDevice{Codec: "sbc_xq_453", Failed: both[:1]}, "sbc"},
		{"both failed", "sbc_xq_552", btDevice{Failed: both}, "sbc"},
		{"Standard is never left", "sbc", btDevice{Failed: both}, ""},
	} {
		if got := leaveFor(c.have, c.rec); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The user chose High, it was switched to once, and the device connected
// at Standard after that: the app must not claim that High plays.
func TestReconnectedBelowTheChoice(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	if err := (api{}).SetBtDeviceCodec(soundcore, "sbc_xq_453"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	w, ok := levelWanted(soundcore, now)
	if !ok {
		t.Fatal("the choice is to be carried out")
	}
	state := func() btDeviceState {
		b := btDeviceState{CodecNow: "sbc"}
		w, _ := levelWanted(soundcore, now)
		b.show(btDeviceRecord(soundcore).Codec, w.level)
		return b
	}
	if b := state(); b.Level != "sbc_xq_453" || b.Reason != "" {
		t.Errorf("while it is switched: %+v", b)
	}
	levelDone(soundcore, w)
	if b := state(); b.Level != "sbc" || b.Choice != "sbc_xq_453" || b.Reason != "reconnected" {
		t.Errorf("show what plays, and that it is not the choice: %+v", b)
	}
	if _, ok := levelWanted(soundcore, now); ok {
		t.Error("the choice was carried out")
	}
	b := btDeviceState{CodecNow: "sbc", next: "sbc_xq_453"}
	if b.show("sbc_xq_453", ""); b.Level != "sbc_xq_453" || b.Reason != "" {
		t.Errorf("about to be switched to the choice: %+v", b)
	}
	b = btDeviceState{CodecNow: "sbc", Reason: "unsupported"}
	if b.show("sbc_xq_453", ""); b.Reason != "unsupported" {
		t.Errorf("the better reason stays: %+v", b)
	}
	b = btDeviceState{CodecNow: "sbc"}
	if b.show("", ""); b.Reason != "" || b.Level != "sbc" {
		t.Errorf("no choice, nothing to explain: %+v", b)
	}
}

func TestAChoiceIsCarriedOutOnceAndSoon(t *testing.T) {
	now := time.Unix(1000, 0)
	wantLevel(earbuds, "sbc_xq_453", now)
	old, _ := levelWanted(earbuds, now)
	wantLevel(earbuds, "sbc", now.Add(time.Second))
	levelDone(earbuds, old)
	if w, ok := levelWanted(earbuds, now.Add(time.Second)); !ok || w.level != "sbc" {
		t.Error("a newer choice stays when the older one is done")
	}
	if _, ok := levelWanted(earbuds, now.Add(btWantFor+2*time.Second)); ok {
		t.Error("an old choice must not surprise the user at a later connection")
	}
}

// The records of older versions, with what is new empty.
func TestOldRecordsAreKept(t *testing.T) {
	var s settings
	old := `{"btCodec":"sbc_xq_552","btDevices":{"` + soundcore + `":{"name":"Box","codec":"sbc_xq_552","refused":["sbc_xq_453"],"told":true,"failed":["sbc_xq_552"],"proven":["sbc_xq_453"]}}}`
	if err := json.Unmarshal([]byte(old), &s); err != nil {
		t.Fatal(err)
	}
	d := s.BtDevices[soundcore]
	if d.Codec != "sbc_xq_552" || !d.Told || !slices.Equal(d.Failed, []string{"sbc_xq_552"}) || !slices.Equal(d.Proven, []string{"sbc_xq_453"}) {
		t.Errorf("record: %+v", d)
	}
}

// Older versions made Standard the choice after a failure, and called a
// level good after 20 seconds of sound.
func TestMigrateBtDevices(t *testing.T) {
	old := map[string]btDevice{
		soundcore: {Name: "Box", Codec: "sbc", Failed: []string{"sbc_xq_552"}, Proven: []string{"sbc_xq_453"}},
		earbuds:   {Codec: "sbc", Told: true},
	}
	got, changed := migrateBtDevices(old)
	d := got[soundcore]
	if !changed || d.Codec != "" || !d.Forget || len(d.Proven) != 0 || len(d.Failed) != 1 || !slices.Equal(d.OldProven, []string{"sbc_xq_453"}) || d.Name != "Box" {
		t.Errorf("record: %+v", d)
	}
	if d := got[earbuds]; d.Codec != "sbc" || !d.Forget || !d.Told {
		t.Errorf("a real choice stays, and BlueZ may remember another level: %+v", d)
	}
	// the version before this one: its results count
	d = btDevice{Codec: "sbc", Rule: 2, Proven: []string{"sbc_xq_453"}, Failed: []string{"sbc_xq_552"}}
	if got, changed := migrateBtDevices(map[string]btDevice{earbuds: d}); !changed || !got[earbuds].Forget || got[earbuds].Codec != "sbc" || len(got[earbuds].Proven) != 1 {
		t.Errorf("rule 2: %+v", got)
	}
	if _, again := migrateBtDevices(got); again {
		t.Error("only once")
	}
	useTempSettings(t, settings{})
	passLevel(earbuds, "sbc_xq_453")
	if _, again := migrateBtDevices(savedSettings(t).BtDevices); again {
		t.Error("new results count")
	}
}

func TestSavingAtTheSameTimeLosesNothing(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := fmt.Sprintf("00:11:22:AA:BB:%02d", i)
			if err := updateBtDevice(key, func(d *btDevice) { d.Told = true }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(savedSettings(t).BtDevices); n != 20 {
		t.Errorf("%d of 20 in the file", n)
	}
}

func TestCutOff(t *testing.T) {
	for err, want := range map[error]bool{context.DeadlineExceeded: true, exec.ErrWaitDelay: true, errors.New("no such codec"): false, nil: false} {
		if cutOff(err) != want {
			t.Errorf("%v", err)
		}
	}
}

func TestTheChoiceAfterAReconnect(t *testing.T) {
	all := map[string]int{"sbc": 328, "sbc_xq_453": 452, "sbc_xq_552": 551}
	high, highest := "sbc_xq_453", "sbc_xq_552"
	for _, c := range []struct {
		name, have string
		rec        btDevice
		rates      map[string]int
		want       string
	}{
		{"no choice: what it connected at stays", high, btDevice{Proven: []string{high}}, all, ""},
		{"at the choice", high, btDevice{Codec: high, Proven: []string{high}}, all, ""},
		{"Standard chosen, BlueZ opened High", high, btDevice{Codec: "sbc", Proven: []string{high}}, all, "sbc"},
		{"Standard chosen, BlueZ opened the untested highest level", highest, btDevice{Codec: "sbc"}, nil, "sbc"},
		{"High chosen, BlueZ opened Highest", highest, btDevice{Codec: high, Proven: []string{high, highest}}, all, high},
		{"High chosen but not tested, BlueZ opened Highest", highest, btDevice{Codec: high}, all, "sbc"},
		{"High chosen, came back at Standard", "sbc", btDevice{Codec: high, Proven: []string{high}}, all, high},
		{"not tested: never by itself", "sbc", btDevice{Codec: high}, all, ""},
		{"failed: never by itself", "sbc", btDevice{Codec: high, Proven: []string{high}, Failed: []string{high}}, all, ""},
		{"not offered now", "sbc", btDevice{Codec: high, Proven: []string{high}}, map[string]int{"sbc": 328}, ""},
		{"the choice failed: the best level that passed", "sbc", btDevice{Proven: []string{high}, Failed: []string{highest}}, all, high},
		{"the choice failed, nothing passed", "sbc", btDevice{Failed: []string{highest}}, all, ""},
		{"the choice failed, untested level opened", high, btDevice{Failed: []string{highest}}, all, "sbc"},
		{"unknown codec: leave it alone", "aptx", btDevice{Codec: "sbc"}, all, ""},
	} {
		if got := choiceLevel(c.have, c.rec, c.rates); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEveryChoiceMakesBlueZForget(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	if err := (api{}).SetBtDeviceCodec(earbuds, "sbc_xq_453"); err != nil {
		t.Fatal(err)
	}
	d := btDeviceRecord(earbuds)
	if !d.Forget {
		t.Error("the switch may never reach BlueZ, which may remember Highest")
	}
	if !remembered(d, "sbc_xq_453", "sbc_xq_453") {
		t.Error("switched: BlueZ remembers the choice")
	}
}

// A choice that failed is followed by one switch to the level that worked.
func TestOneSwitchAfterTheChoiceFailed(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	btc.Lock()
	defer btc.Unlock()
	oldAuto, oldRuns, oldTrials := btc.auto, btc.autoRuns, btc.trials
	defer func() {
		btc.auto, btc.autoRuns, btc.trials = oldAuto, oldRuns, oldTrials
		stopRecover(earbuds)
	}()
	for _, c := range []struct {
		name   string
		proven []string
		run    autoRun
		done   bool
	}{
		{"a lower level worked", []string{"sbc_xq_453"}, autoRun{}, false},
		{"nothing worked", nil, autoRun{}, true},
		{"the service had switched it by itself", []string{"sbc_xq_453"}, autoRun{at: time.Now()}, true},
	} {
		btc.auto, btc.autoRuns = map[string]bool{"card": true}, map[string]autoRun{earbuds: c.run}
		// known to have failed: no notification from the test
		saveBtDevice(earbuds, func(d *btDevice) {
			d.Codec, d.Proven, d.Failed = "sbc_xq_552", c.proven, []string{"sbc_xq_552"}
		})
		levelFailed("card", earbuds, "Earbuds", "sbc_xq_552", "test")
		if btc.auto["card"] != c.done {
			t.Errorf("%s: no more switches %v, want %v", c.name, !c.done, c.done)
		}
		if !recovering(earbuds) {
			t.Errorf("%s: the switch must wait for the recovery", c.name)
		}
	}
}

func TestWhenTheChoiceIsFollowed(t *testing.T) {
	std, high := btDevice{Codec: "sbc", Proven: []string{"sbc_xq_453"}}, btDevice{Codec: "sbc_xq_453", Proven: []string{"sbc_xq_453"}}
	rates := map[string]int{"sbc": 328, "sbc_xq_453": 452}
	for _, c := range []struct {
		name string
		look autoLook
		to   string
		now  bool
	}{
		{"down: early, before the music", autoLook{have: "sbc_xq_453", rec: std, rates: rates, age: btQuick}, "sbc", true},
		{"up: once the connection stands", autoLook{have: "sbc", rec: high, rates: rates, age: btQuick}, "sbc_xq_453", false},
		{"up", autoLook{have: "sbc", rec: high, rates: rates, age: btCalm, calm: true}, "sbc_xq_453", true},
		{"up: not while it plays", autoLook{have: "sbc", rec: high, rates: rates, age: btCalm, calm: true, plays: true}, "sbc_xq_453", false},
		{"up: not while something changes", autoLook{have: "sbc", rec: high, rates: rates, age: btCalm}, "sbc_xq_453", false},
		{"once per connection", autoLook{have: "sbc", rec: high, rates: rates, age: time.Hour, done: true}, "", false},
		{"up: not while the music is being recovered", autoLook{have: "sbc", rec: high, rates: rates, age: time.Hour, calm: true, recovering: true}, "sbc_xq_453", false},
		{"down: also then", autoLook{have: "sbc_xq_453", rec: std, rates: rates, age: btQuick, recovering: true}, "sbc", true},
		{"not in a call, but after it", autoLook{have: "sbc", rec: high, rates: rates, age: time.Hour, calm: true, call: true}, "sbc_xq_453", false},
	} {
		if to, now := c.look.next(); to != c.to || now != c.now {
			t.Errorf("%s: %q %v, want %q %v", c.name, to, now, c.to, c.now)
		}
	}
}

// Earbuds that drop the connection because of the switch, and come back,
// must not be switched over and over. It is decided once per connection.
func TestNoSwitchingLoopOverConnections(t *testing.T) {
	btc.Lock()
	defer btc.Unlock()
	oldRuns, oldDrops := btc.autoRuns, liveBluez.drops
	defer func() {
		btc.autoRuns, liveBluez.drops = oldRuns, oldDrops
		recovery.Lock()
		recovery.dropped = nil
		recovery.Unlock()
	}()
	now := time.Unix(1000, 0)
	begin := func() { btc.autoRuns, liveBluez.drops = nil, map[string]btDrop{} }
	// one switch, the end of that connection, and the next one 3 s later
	round := func(held time.Duration, reason string) bool {
		autoDone("card", earbuds, now)
		now = now.Add(held)
		liveBluez.drops[earbuds] = btDrop{reason, now}
		now = now.Add(3 * time.Second)
		return autoBarred(earbuds, now)
	}
	next := func() bool { // a connection without a switch
		now = now.Add(time.Minute)
		liveBluez.drops[earbuds] = btDrop{"org.bluez.Reason.Remote", now}
		return autoBarred(earbuds, now)
	}
	btc.auto = map[string]bool{}
	begin()
	if next() {
		t.Error("never switched")
	}
	if !round(5*time.Second, "org.bluez.Reason.Remote") || !round(58*time.Second, dropTimeout) {
		t.Error("dropped right after the switch")
	}
	begin()
	if round(5*time.Second, dropLocal) || round(time.Hour, "org.bluez.Reason.Remote") {
		t.Error("the user disconnected it, or it played for long")
	}
	begin()
	if round(2*time.Minute, "x") || round(2*time.Minute, "x") || !round(2*time.Minute, "x") || !next() {
		t.Error("the third short connection in a row is enough")
	}
	if now = now.Add(autoForget); next() {
		t.Error("for some time, not for good")
	}
	// earbuds that go into the case after a short session, day after day
	begin()
	for day := 0; day < 5; day++ {
		autoDone("card", earbuds, now)
		now = now.Add(time.Duration(day+1) * 50 * time.Second)
		liveBluez.drops[earbuds] = btDrop{"org.bluez.Reason.Remote", now}
		if now = now.Add(20 * time.Minute); autoBarred(earbuds, now) {
			t.Error("a short session is no loop: it did not come back at once")
		}
	}
	// a card that is made anew in a connection keeps the first answer
	begin()
	if !round(5*time.Second, "x") || !autoBarred(earbuds, now.Add(20*time.Minute)) {
		t.Error("asked twice in one connection")
	}
	begin()
	now = now.Add(time.Minute)
	liveBluez.drops[earbuds] = btDrop{dropLocal, now}
	if autoBarred(earbuds, now) {
		t.Error("the user disconnected it since")
	}
	// the card goes and comes back while the device stays connected
	begin()
	liveBluez.drops[earbuds] = btDrop{dropLocal, now}
	autoDone("card", earbuds, now.Add(time.Second))
	for i := 0; i < 3; i++ {
		if now = now.Add(10 * time.Minute); !autoBarred(earbuds, now) {
			t.Error("still the same connection: it was switched already")
		}
	}
	if now = now.Add(autoForget); autoBarred(earbuds, now) {
		t.Error("the end of that connection may have been missed")
	}
	// the service itself disconnected it, because it hung after the switch
	begin()
	autoDone("card", earbuds, now)
	recovery.Lock()
	recovery.dropped = map[string]time.Time{earbuds: now.Add(20 * time.Minute)}
	recovery.Unlock()
	now = now.Add(20*time.Minute + time.Second)
	liveBluez.drops[earbuds] = btDrop{dropLocal, now}
	if !autoBarred(earbuds, now) || !next() {
		t.Error("it would hang again, at every connection")
	}
}

// High was played, so BlueZ remembers it. The earbuds connect by themselves
// at Standard, which BlueZ does not store, and the user chooses Standard:
// nothing is switched, and the next connection from the phone would open
// High.
func TestChoosingWhatAlreadyPlaysMakesBlueZForget(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat"})
	passLevel(earbuds, "sbc_xq_453")
	if err := (api{}).SetBtDeviceCodec(earbuds, "sbc"); err != nil {
		t.Fatal(err)
	}
	d := btDeviceRecord(earbuds)
	if !d.Forget {
		t.Fatal("BlueZ has to forget what it remembers")
	}
	if remembered(d, "sbc", "") {
		t.Error("connected at Standard by itself: that proves nothing about BlueZ")
	}
	if !remembered(d, "sbc", "sbc") {
		t.Error("we switched it to Standard: BlueZ stored that")
	}
	if remembered(d, "sbc_xq_453", "sbc_xq_453") {
		t.Error("still at the level it is to leave")
	}
	if remembered(btDevice{Failed: []string{"sbc_xq_453"}, Forget: true}, "sbc_xq_453", "sbc_xq_453") {
		t.Error("a failed level is never the right memory")
	}
}
