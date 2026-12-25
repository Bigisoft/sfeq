package main

// Bluetooth music quality: Sailfish plays A2DP with plain SBC (about 330
// kbit/s). PulseAudio also offers SBC XQ, the same codec in dual channel
// mode with a higher bitpool (453 or 552 kbit/s), but never selects it.
//
// The level belongs to one device (by its Bluetooth address) and is changed
// only when the user chooses one: one switch, once, never again at the next
// connection. Until then a device plays what it connected with, which is
// Standard for a new one. BlueZ itself opens the last format again.
//
// What a device can use is found out in two steps, without a list:
//   - A level is offered only if the device's own SBC capabilities, read
//     from BlueZ, allow it and it is better there than the one below it (the
//     device's highest bitpool may make two levels equal).
//   - That a device allows a level does not mean that it can play it. A
//     level is on trial when the user chooses it (see bttrial.go). An A2DP
//     sink has to take 512 kbit/s; the app warns before a level above that
//     until it has passed.
//
// The only switch the service makes by itself is away from a level that
// failed on the device, to the best one that passed. That one is made at once
// when the card appears, before anything else plays.
//
// Switching the codec while the device is still setting up its connection
// breaks it, so a level the user chooses is switched to once the card has
// been in music mode for a few seconds.

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// from best to plain
var btCodecs = []string{"sbc_xq_552", "sbc_xq_453", "sbc"}

const (
	btSettle = 6 * time.Second
	// a choice that could not be carried out by then is dropped, so that it
	// does not surprise the user at a later connection
	btWantFor = 2 * time.Minute
)

var btc struct {
	sync.Mutex
	seen map[string]time.Time // card -> since when it is in A2DP mode
	// cards that were moved off a level by the service in this connection
	corrected map[string]bool
	trials    map[string]*btTrial // card -> the level it is trying out
	judged    map[string]string   // card -> the level that passed in this connection
	// the last BlueZ error, logged once and not at every check
	bluezErr string
}

// btLive is what State reports about the connected A2DP device (the first
// one if there are several).
var btLive struct {
	sync.Mutex
	st *btDeviceState
}

type btDeviceState struct {
	Addr     string `json:"addr"`
	Name     string `json:"name"`
	CodecNow string `json:"codecNow"`
	Kbps     int    `json:"kbps"`   // what it plays at, 0: unknown
	Level    string `json:"level"`  // the level being switched to, else codecNow
	Choice   string `json:"choice"` // what the user chose for it, "": nothing yet
	// unsupported: the device takes Standard only; unknown: what it takes
	// could not be read; reconnected: it came back at another level than
	// the chosen one
	Reason string    `json:"reason,omitempty"`
	Levels []btLevel `json:"levels"` // what it can be asked for, from plain to best
	// its radio lacks the 3 Mbit/s mode that PulseAudio lays the highest
	// level out for: a sign that this level may not work, no proof
	SlowRadio bool   `json:"slowRadio,omitempty"`
	card      string // the card it was read from
}

// btLevel is a level on one device. State: "" nothing to say, "proven",
// "testing", "maybe" (not proven, and more than a device has to take),
// "noise" (listed as playing it as noise), "failed" or "refused".
type btLevel struct {
	ID    string `json:"id"`
	Kbps  int    `json:"kbps"` // its real bitrate on this device, 0: unknown
	State string `json:"state,omitempty"`
}

// mustTake is the bitrate every A2DP sink has to support for two channels.
const mustTake = 512

func levelStates(rates map[string]int, rec btDevice, have string, noise bool) []btLevel {
	var res []btLevel
	for i := len(btCodecs) - 1; i >= 0; i-- {
		id := btCodecs[i]
		kbps, ok := rates[id]
		if !ok && id != "sbc" && id != have {
			continue
		}
		l := btLevel{ID: id, Kbps: kbps}
		switch {
		case id == "sbc":
		case slices.Contains(rec.Failed, id):
			l.State = "failed"
		case slices.Contains(rec.Refused, id):
			l.State = "refused"
		case rec.Trial == id:
			l.State = "testing"
		case slices.Contains(rec.Proven, id):
			l.State = "proven"
		case noise:
			l.State = "noise"
		case kbps > mustTake:
			l.State = "maybe"
		}
		res = append(res, l)
	}
	return res
}

// show fills in what changes between two checks: the user's choice and the
// level being switched to, "" for none.
func (b *btDeviceState) show(choice, switching string) {
	b.Choice, b.Level = choice, b.CodecNow
	if switching != "" {
		b.Level = switching
	} else if choice != "" && choice != b.CodecNow && b.Reason == "" {
		b.Reason = "reconnected"
	}
}

// btDevice is what the service keeps per Bluetooth device, by address.
type btDevice struct {
	Name      string   `json:"name,omitempty"`
	Codec     string   `json:"codec,omitempty"`     // the user's choice, "" for none
	Refused   []string `json:"refused,omitempty"`   // levels switch-codec rejected
	Told      bool     `json:"told,omitempty"`      // the SBC XQ notification was shown
	Failed    []string `json:"failed,omitempty"`    // levels that gave no sound, until chosen again
	Proven    []string `json:"proven,omitempty"`    // levels that passed the trial
	Trial     string   `json:"trial,omitempty"`     // the level it is trying out
	Forget    bool     `json:"forget,omitempty"`    // BlueZ may still open a level that failed (see btforget.go)
	Rule      int      `json:"rule,omitempty"`      // the btRule its results were judged by
	OldProven []string `json:"oldProven,omitempty"` // levels that passed an older, shorter trial
	Fast      string   `json:"fast,omitempty"`      // its radio has the 3 Mbit/s mode: yes or no, "" unknown
}

// wanted holds the levels the user chose that are still to be switched to.
var wanted struct {
	sync.Mutex
	m map[string]wantedLevel // by device
}

type wantedLevel struct {
	level string
	at    time.Time
}

func wantLevel(key, level string, now time.Time) {
	wanted.Lock()
	defer wanted.Unlock()
	if wanted.m == nil {
		wanted.m = map[string]wantedLevel{}
	}
	delete(wanted.m, key)
	if level != "" {
		wanted.m[key] = wantedLevel{level, now}
	}
}

func levelWanted(key string, now time.Time) (wantedLevel, bool) {
	wanted.Lock()
	defer wanted.Unlock()
	w, ok := wanted.m[key]
	if ok && now.Sub(w.at) > btWantFor {
		delete(wanted.m, key)
		ok = false
	}
	return w, ok
}

// levelDone: this choice was carried out, or cannot be; a newer one stays.
func levelDone(key string, w wantedLevel) {
	wanted.Lock()
	defer wanted.Unlock()
	if wanted.m[key] == w {
		delete(wanted.m, key)
	}
}

type btCard struct{ name, desc string }

var reCardDesc = regexp.MustCompile(`(?m)^\s+(?:bluez\.alias|device\.description) = "(.*)"$`)

// a2dpCards returns the Bluetooth cards that play music now (A2DP).
func a2dpCards() []btCard {
	out, err := pactl("list", "cards")
	if err != nil {
		return nil
	}
	var cards []btCard
	for _, blk := range strings.Split(out, "Card #") {
		if m := reCardBlock.FindStringSubmatch(blk); m != nil && m[2] == "a2dp_sink" {
			c := btCard{name: m[1]}
			if d := reCardDesc.FindStringSubmatch(blk); d != nil {
				c.desc = d[1]
			}
			cards = append(cards, c)
		}
	}
	return cards
}

func liveFixOps(card string) fixOps {
	return fixOps{
		codec: func() string { return cardCodec(card) },
		switchTo: func(level string) error {
			return switchCard(card, func() error { return switchCodec(card, level) })
		},
		now: time.Now, sleep: time.Sleep,
	}
}

func switchCodec(card, level string) error {
	_, err := pactl("send-message", "/card/"+card+"/bluez", "switch-codec", `"`+level+`"`)
	return err
}

// cutOff: a pactl call was ended because it took too long.
func cutOff(err error) bool {
	var e *exec.ExitError
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exec.ErrWaitDelay) ||
		errors.As(err, &e) && e.ExitCode() == -1
}

func cardCodec(card string) string {
	out, err := pactl("send-message", "/card/"+card+"/bluez", "get-codec")
	if err != nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(out), `"`)
}

func codecRank(c string) int {
	for i, x := range btCodecs {
		if x == c {
			return i
		}
	}
	return -1
}

var reBtAddr = regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){5}$`)

// cardAddr: the Bluetooth address of bluez_card.XX_XX_XX_XX_XX_XX, "" if
// the name is not one.
func cardAddr(card string) string {
	a, ok := strings.CutPrefix(card, "bluez_card.")
	if !ok {
		return ""
	}
	a = normBtAddr(a)
	if !reBtAddr.MatchString(a) {
		return ""
	}
	return a
}

// leaveFor returns the level to switch a device to at once because it
// must not play the one it has, "" if that one may stay.
func leaveFor(have string, rec btDevice) string {
	if slices.Contains(rec.Failed, have) {
		return restLevel(rec)
	}
	return ""
}

// restLevel is what a device plays after a failure: below every level that
// failed the user's choice, if that is Standard or passed, else the best
// level that passed, else Standard. Never one that is untried.
func restLevel(rec btDevice) string {
	below := 0
	for i, l := range btCodecs {
		if slices.Contains(rec.Failed, l) {
			below = i + 1
		}
	}
	good := func(l string) bool { return l == "sbc" || slices.Contains(rec.Proven, l) }
	if r := codecRank(rec.Codec); r >= below && good(rec.Codec) {
		return rec.Codec
	}
	for _, l := range btCodecs[min(below, len(btCodecs)):] {
		if good(l) {
			return l
		}
	}
	return "sbc"
}

// btRule counts how results are judged; it goes up when old ones count for
// less.
const btRule = 2

// migrateBtDevices adapts records of older versions. They made Standard the
// choice after a failure, and a level passed after 20 seconds of sound; such
// a level is tested again.
func migrateBtDevices(old map[string]btDevice) (map[string]btDevice, bool) {
	m, changed := make(map[string]btDevice, len(old)), false
	for k, d := range old {
		if d.Rule < btRule {
			changed = true
			d.Rule = btRule
			d.OldProven, d.Proven = d.Proven, nil
			if len(d.Failed) > 0 {
				d.Forget = true
				if d.Codec == "sbc" {
					d.Codec = ""
				}
			}
		}
		m[k] = d
	}
	return m, changed
}

// btDeviceRecord returns a copy of the record of a device.
func btDeviceRecord(addr string) btDevice {
	mu.Lock()
	defer mu.Unlock()
	d := cur.BtDevices[addr]
	d.Refused = slices.Clone(d.Refused)
	return d
}

// updateBtDevice changes the record of a device and saves the settings.
// The map is replaced, never changed in place, so copies of the settings
// taken earlier stay as they were.
func updateBtDevice(addr string, fn func(*btDevice)) error {
	mu.Lock()
	m := make(map[string]btDevice, len(cur.BtDevices)+1)
	for k, d := range cur.BtDevices {
		m[k] = d
	}
	d := m[addr]
	d.Refused = slices.Clone(d.Refused)
	fn(&d)
	d.Rule = btRule
	m[addr] = d
	cur.BtDevices = m
	mu.Unlock()
	return save()
}

// btCardState is what is known about a card in music mode.
type btCardState struct {
	key, name, match string // record key, the user's name for it, its own name
	have             string
	leave            string         // the level to switch to because it must not stay at this one
	rates            map[string]int // the levels it can play and their bitrates
	why              string
	levels           []btLevel
	rec              btDevice
	info             btDeviceInfo
}

// readBtCard reads the level a card plays and what its device can do; the
// error is BlueZ's, the rest is filled in then too.
func readBtCard(card btCard) (btCardState, error) {
	c := btCardState{have: cardCodec(card.name), info: btDeviceInfo{adapter: -1}}
	if codecRank(c.have) < 0 {
		return c, nil
	}
	var err error
	addr := cardAddr(card.name)
	c.key = addr
	if addr == "" {
		c.key = card.name
	} else {
		c.info, err = bluez.lookup(addr)
	}
	// the quirks list holds the device's own name; without BlueZ the
	// card's name for it is the best there is
	c.match = c.info.Name
	if c.match == "" {
		c.match = card.desc
	}
	c.name = c.info.Alias
	if c.name == "" {
		c.name = c.match
	}
	c.rec = btDeviceRecord(c.key)
	c.rates = levelRates(c.info.caps, c.info.conf.freq)
	c.leave = leaveFor(c.have, c.rec)
	c.levels = levelStates(c.rates, c.rec, c.have, quirkNo(loadQuirks(quirkPaths...), "sbc-xq", c.match, addr))
	switch {
	case len(c.info.caps) == 0:
		c.why = "unknown"
	case len(c.rates) < 2:
		c.why = "unsupported"
	}
	return c, err
}

// checkBtCodec runs on card events and when the user changes a level.
func checkBtCodec() {
	btc.Lock()
	defer btc.Unlock()
	if btc.seen == nil {
		btc.seen = map[string]time.Time{}
	}
	if btc.corrected == nil {
		btc.corrected = map[string]bool{}
	}
	btLive.Lock()
	prev := btLive.st
	btLive.Unlock()
	var live *btDeviceState
	present := map[string]bool{}
	for _, card := range a2dpCards() {
		present[card.name] = true
		since, ok := btc.seen[card.name]
		if !ok {
			newBtCard(card)
			btc.seen[card.name] = time.Now()
			time.AfterFunc(btQuick, checkBtCodec)
			time.AfterFunc(btSettle+time.Second, checkBtCodec)
			continue
		}
		age := time.Since(since)
		if age < btQuick || age < btSettle && btc.corrected[card.name] {
			if live == nil && prev != nil && prev.card == card.name {
				live = prev // settling after a switch: keep showing it
			}
			continue
		}
		c, err := readBtCard(card)
		if c.key == "" {
			continue // unknown codec or not ready: leave it alone
		}
		if err == nil {
			btc.bluezErr = ""
		} else if err.Error() != btc.bluezErr {
			btc.bluezErr = err.Error()
			log.Printf("bluetooth music: BlueZ: %v (going by the card's name)", err)
		}
		deviceNames.add(card.desc, c.match, c.name)
		if c.name != "" && c.rec.Name != c.name {
			saveBtDevice(c.key, func(d *btDevice) { d.Name = c.name })
		}
		if f := radioFast(c.key); f != "" && c.rec.Fast != f {
			saveBtDevice(c.key, func(d *btDevice) { d.Fast = f })
			c.rec.Fast = f
		}
		shown := live == nil
		if shown {
			live = &btDeviceState{Addr: c.key, Name: c.name, CodecNow: c.have, Reason: c.why, Levels: c.levels,
				SlowRadio: c.rec.Fast == "no", card: card.name}
			if c.info.confOK {
				live.Kbps = c.info.conf.kbps()
			}
		}
		if t := btc.trials[card.name]; t != nil && t.level != c.have {
			endTrial(card.name) // it plays another level now
			setTrial(c.key, "")
		}
		if c.leave != "" {
			// it was switched when it appeared, but still plays that level
			if btc.corrected[card.name] {
				levelFailed(card.name, c.key, c.name, c.have, "it could not be moved to another level")
				btc.seen[card.name] = time.Now()
				continue
			}
			btc.corrected[card.name] = true
			switchLevel(card.name, c, c.leave, "it failed on this device")
			continue
		}
		if c.have != "sbc" && btc.trials[card.name] == nil && btc.judged[card.name] != c.have {
			// BlueZ connected it at this level
			unproven := needsTrial(c.rec, c.have)
			if unproven {
				setTrial(c.key, c.have)
			}
			beginTrial(card.name, c.key, c.name, c.have, c.info.adapter, false, !unproven)
		}
		if c.rec.Forget && age >= btSettle {
			// it connected at this level or was switched to it, so BlueZ
			// remembers this one now
			saveBtDevice(c.key, func(d *btDevice) { d.Forget = false })
		}
		w, ok := levelWanted(c.key, time.Now())
		switch {
		case !ok:
			continue
		case w.level == c.have:
			levelDone(c.key, w)
			continue
		case age < btSettle:
			continue
		case w.level != "sbc" && c.rates[w.level] == 0:
			if err != nil {
				continue // BlueZ did not answer: ask again at the next look
			}
			log.Printf("bluetooth music: %s cannot use %s", card.name, w.level)
			saveBtDevice(c.key, func(d *btDevice) { d.Codec = "" })
			levelDone(c.key, w)
			continue
		}
		done := switchLevel(card.name, c, w.level, "the user's choice")
		levelDone(c.key, w)
		if done && shown {
			live.CodecNow, live.Kbps = w.level, 0
		}
	}
	// devices that are gone or left music mode settle again when back
	for card := range btc.seen {
		if !present[card] {
			delete(btc.seen, card)
			delete(btc.corrected, card)
			delete(btc.judged, card)
		}
	}
	btLive.Lock()
	btLive.st = live
	btLive.Unlock()
}

// newBtCard looks at a card that just appeared. The device may hang again at
// a level that failed on it: leave it before anything else plays; btc is
// locked.
func newBtCard(card btCard) {
	addr := cardAddr(card.name)
	key := addr
	if addr == "" {
		key = card.name
	}
	rec := btDeviceRecord(key)
	var was string
	needed, ok := quickFix(liveFixOps(card.name), func(have string) string {
		was = have
		return leaveFor(have, rec)
	})
	if !needed {
		if c, _ := readBtCard(card); c.key != "" && needsTrial(c.rec, c.have) {
			// it may hang before the first regular look
			setTrial(c.key, c.have)
			beginTrial(card.name, c.key, c.name, c.have, c.info.adapter, false, false)
		}
		return
	}
	btc.corrected[card.name] = true
	if !ok {
		levelFailed(card.name, key, card.desc, was, "it could not be moved to another level")
		return
	}
	log.Printf("bluetooth music: %s connected at %s, which failed on it: moved to %s", card.name, was, leaveFor(was, rec))
	startRecover(key, card.desc) // looks after it until the music channel stands
}

// switchLevel makes one switch; btc is locked. False: the device did not
// take the level.
func switchLevel(card string, c btCardState, level, why string) bool {
	onTrial := needsTrial(c.rec, level)
	if onTrial {
		setTrial(c.key, level) // before the switch: it may be the last thing that works
	}
	// the switch recreates the card's sink: keep the music playing
	err := switchCard(card, func() error { return switchCodec(card, level) })
	if cutOff(err) {
		// the sound service hangs, and may still make the switch: that is
		// no answer, and it says nothing about this level
		log.Printf("bluetooth music: %s: no answer to the switch to %s", card, level)
		if !waitCodec(card, level, btSettle) {
			if onTrial {
				setTrial(c.key, "")
			}
			startRecover(c.key, c.name)
			return false
		}
		err = nil
	}
	if err != nil {
		log.Printf("bluetooth music: %s refused %s: %v", card, level, err)
		if level == "sbc" || c.leave != "" {
			startRecover(c.key, c.name) // it may hang
			return false                // the choice stays, the app says what plays
		}
		saveBtDevice(c.key, func(d *btDevice) {
			d.Refused, d.Codec = with(d.Refused, level), ""
			if d.Trial == level {
				d.Trial = ""
			}
		})
		return false
	}
	onTrial = onTrial && level != "sbc"
	// settle again before anything else, then look again
	defer func() {
		btc.seen[card] = time.Now()
		time.AfterFunc(btQuick, checkBtCodec)
		time.AfterFunc(btSettle+time.Second, checkBtCodec)
	}()
	if level == "sbc" {
		startRecover(c.key, c.name) // looks after it until the music channel stands
	} else {
		if onTrial && !waitCodec(card, level, btSettle) {
			levelFailed(card, c.key, c.name, level, "the switch did not come through")
			return false
		}
		beginTrial(card, c.key, c.name, level, c.info.adapter, true, !onTrial)
	}
	log.Printf("bluetooth music: %s switched from %s to %s (%s)", card, c.have, level, why)
	if level != "sbc" && !c.rec.Told && cardAddr(card) != "" {
		if err := notifyXQ(c.key, c.name); err != nil {
			log.Printf("bluetooth music: notification: %v", err)
		} else {
			saveBtDevice(c.key, func(d *btDevice) { d.Told = true })
		}
	}
	return true
}

// SetBtDeviceCodec is the user's choice for one Bluetooth device: sbc,
// sbc_xq_453 or sbc_xq_552; "" takes the choice back and switches nothing.
// The device is switched once. The levels it refused and the failure of the
// chosen level are forgotten, so choosing is always a new try. The notification after
// the first switch to SBC XQ calls it with "sbc".
func (api) SetBtDeviceCodec(addr, codec string) *dbus.Error {
	a := normBtAddr(addr)
	if !reBtAddr.MatchString(a) {
		return dbus.MakeFailedError(errors.New("not a Bluetooth address: " + addr))
	}
	if codec != "" && codecRank(codec) < 0 {
		return dbus.MakeFailedError(errors.New("unknown level: " + codec))
	}
	err := updateBtDevice(a, func(d *btDevice) {
		d.Codec = codec
		d.Refused = nil
		d.Failed = without(d.Failed, codec)
		if codec != "" && codec != "sbc" {
			d.Forget = false // the user wants it to be remembered
		}
	})
	if codec != "" && codec != "sbc" {
		stopRecover(a) // a new trial of what the user wants
	}
	wantLevel(a, codec, time.Now())
	go checkBtCodec()
	if err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}

// currentBtDevice: a copy of the connected A2DP device's state, nil when
// none.
func currentBtDevice() *btDeviceState {
	btLive.Lock()
	defer btLive.Unlock()
	if btLive.st == nil {
		return nil
	}
	st := *btLive.st
	return &st
}
