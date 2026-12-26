package main

// Bluetooth music quality: Sailfish plays A2DP with plain SBC (about 330
// kbit/s). PulseAudio also offers SBC XQ, the same codec in dual channel
// mode with a higher bitpool (453 or 552 kbit/s), but never selects it.
//
// The level belongs to one device (by its Bluetooth address), and what the
// user chose is what plays, also after a reconnect. A new device plays what
// it connected with, which is Standard.
//
// BlueZ opens the last format again when the phone connects a device, but
// it stores only a format the phone opened: a device that connects by itself
// picks its own, and that changes nothing in BlueZ's memory. So a device can
// come back at another level than the chosen one, either way. Then it is
// switched once per connection (choiceLevel), never in a call, and never to
// a level that has not passed on it. If BlueZ remembers a level that is not
// wanted any more, it is made to forget it while the device is away
// (btforget.go), so that the level is not opened at all.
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
// A device that connected at a level that failed on it is moved away as soon
// as the card appears, before anything else plays, to the best one that
// passed. So is one at an untested level that the user did not choose:
// whenever it leaves that level, it has to answer a pause there, and that is
// least likely to go wrong before music has started.
//
// Switching the codec while the device is still setting up its connection
// breaks it, so all other switches wait until the card has been in music
// mode for a few seconds.

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

// from best to plain
var btCodecs = []string{"sbc_xq_552", "sbc_xq_453", "sbc"}

const (
	btSettle = 6 * time.Second
	// A switch right after a connection, or while BlueZ waits for the device
	// to start or stop the music channel, is what it takes worst. Up is no hurry: it
	// waits until the device is connected for so long and nothing plays.
	btCalm = 10 * time.Second
	// A pause: no stream, output, card or route has changed for so long and
	// nothing plays. Longer than from one song to the next, and than the
	// sound service takes to stop an idle channel, so the switch does not
	// meet that; a moment longer than looksQuiet, so a stream that changed is
	// known.
	btPause = looksQuiet + time.Second
	// a choice that could not be carried out by then is dropped, so that it
	// does not surprise the user at a later connection
	btWantFor = 2 * time.Minute
	btRetry   = 10 * time.Second // look again after BlueZ gave no answer
	autoLater = 30 * time.Second // look again whether the call is over
)

var btc struct {
	sync.Mutex
	seen map[string]time.Time // card -> since when it is in A2DP mode
	// cards that were moved off a level by the service in this connection
	corrected map[string]bool
	auto      map[string]bool     // card -> it was switched in this connection, no more by itself
	autoRuns  map[string]autoRun  // device -> how such switches went
	again     time.Time           // when lookAgain looks
	switched  map[string]string   // card -> the level the service switched it to in this connection
	trials    map[string]*btTrial // card -> the level it is trying out
	judged    map[string]string   // card -> the level that passed in this connection
	unread    int                 // looks in a row without an answer about a device
	missed    bool                // the last switch was not tried, as something plays
	unsure    bool                // or as the sound service gave no answer
	// the last BlueZ error, logged once and not at every check
	bluezErr string
}

// btLive is what State reports about the connected A2DP device (the one in
// use if there are several).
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
	next      string // the user's choice, about to be switched to by itself
	Later     string `json:"later,omitempty"` // the same, at the next pause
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
	if switching == "" {
		switching = b.next
	}
	b.Choice, b.Level = choice, b.CodecNow
	if switching != "" {
		b.Level, b.Later = switching, ""
	} else if b.Later != "" {
		return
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
	Forget    bool     `json:"forget,omitempty"`    // BlueZ may still open a level it must not (see btforget.go)
	Rule      int      `json:"rule,omitempty"`      // the btRule its results were judged by
	OldProven []string `json:"oldProven,omitempty"` // levels that passed an older, shorter trial
	Excused   string   `json:"excused,omitempty"`   // a level that failed when Standard did not start either, until it plays again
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

// keepWanted: it could not be done yet, its time begins anew.
func keepWanted(key string, w wantedLevel, now time.Time) {
	wanted.Lock()
	defer wanted.Unlock()
	if wanted.m[key] == w {
		wanted.m[key] = wantedLevel{w.level, now}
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

// anyWanted: a choice waits, for whatever device.
func anyWanted(now time.Time) bool {
	wanted.Lock()
	defer wanted.Unlock()
	for _, w := range wanted.m {
		if now.Sub(w.at) <= btWantFor {
			return true
		}
	}
	return false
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
	cards, _ := btCards()
	return cards
}

// btCards returns those and the names of all Bluetooth cards, nil if the
// sound service did not answer.
func btCards() (cards []btCard, all map[string]bool) {
	out, err := looks.list("cards")
	if err != nil {
		return nil, nil
	}
	all = map[string]bool{}
	for _, blk := range strings.Split(out, "Card #") {
		m := reCardBlock.FindStringSubmatch(blk)
		if m == nil {
			continue
		}
		all[m[1]] = true
		if m[2] == "a2dp_sink" {
			c := btCard{name: m[1]}
			if d := reCardDesc.FindStringSubmatch(blk); d != nil {
				c.desc = d[1]
			}
			cards = append(cards, c)
		}
	}
	return cards, all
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

// choiceLevel is the level to switch a device to because the user chose it
// and it connected at another one, "" for none. After a choice that failed
// it is the best level that passed. An untested level is never opened by
// itself: the device goes to Standard if it must go down.
func choiceLevel(have string, rec btDevice, rates map[string]int) string {
	choice := rec.Codec
	if choice == "" && len(rec.Failed) > 0 {
		choice = restLevel(rec)
	}
	h, r := codecRank(have), codecRank(choice)
	if h < 0 || r < 0 || h == r {
		return ""
	}
	good := choice == "sbc" || slices.Contains(rec.Proven, choice) && !slices.Contains(rec.Failed, choice)
	switch {
	case r > h && good:
		return choice
	case r > h:
		return "sbc"
	case good && rates[choice] > 0:
		return choice
	}
	return ""
}

// autoLook is what decides about a switch to the user's choice by itself.
type autoLook struct {
	have  string
	rec   btDevice
	rates map[string]int
	done  bool // it was switched in this connection, or must not be
	call  bool
	age   time.Duration // since the card is in music mode
	calm  bool          // the device is connected for btCalm, and nothing changed for btPause
	plays bool          // something plays to it

	recovering bool // its music is being brought back, a switch up would disturb that
}

// next: the level it is going to, "" for none, and whether to switch now.
// Down is early: before the music, and the equalizer waits for it. Up is at
// a pause.
func (a autoLook) next() (to string, now bool) {
	if a.done {
		return "", false
	}
	if to = choiceLevel(a.have, a.rec, a.rates); to == "" {
		return "", false
	}
	if codecRank(to) > codecRank(a.have) {
		return to, !a.call && a.age >= btQuick
	}
	return to, !a.call && a.age >= btCalm && a.calm && !a.plays && !a.recovering
}

// checkLater is replaced in tests, so that none looks into the next one.
var checkLater func(time.Duration) *time.Timer

func init() {
	checkLater = func(d time.Duration) *time.Timer { return time.AfterFunc(d, checkBtCodec) }
}

// lookAgain runs checkBtCodec later, once however often it is asked; btc is
// locked.
func lookAgain(d time.Duration) {
	now := time.Now()
	if btc.again.After(now) && !btc.again.After(now.Add(d)) {
		return
	}
	btc.again = now.Add(d)
	checkLater(d)
}

// autoRun is how a device took the switches the service made by itself.
type autoRun struct {
	at     time.Time // the last switch
	judged time.Time // the end of a connection the answer below is about
	barred bool
	drops  int // so many connections in a row broke soon after a switch
}

const (
	autoAgain  = time.Minute     // a connection that breaks this soon after a switch: not again in the next one
	autoHeld   = 5 * time.Minute // one that lasts this long after it was fine
	autoBack   = 5 * time.Minute // a device that stays away longer did not break, it was put away
	autoDrops  = 3               // so many that broke: no more
	autoForget = time.Hour       // for this long
)

// autoBarred is asked when the card of a device appears: the last switch may
// be why the device is connecting again, so it must not be switched by
// itself. It is one answer per connection, also when the sound service makes
// the card anew. If the service had to disconnect the device after a switch,
// it stays so until the user disconnects it or chooses a level; btc is
// locked.
func autoBarred(key string, now time.Time) bool {
	r, last, ours := btc.autoRuns[key], liveBluez.lastDrop(key), recoverDropped(key)
	switch {
	case r.at.IsZero():
		return false
	case last.reason == dropLocal && last.at.After(r.at) && last.at.After(ours.Add(recoverHang)):
		delete(btc.autoRuns, key) // the user ended the connection
		return false
	case ours.After(r.at): // it hung
		return true
	case !last.at.After(r.at): // still connected, as far as BlueZ told
		return now.Sub(r.at) < autoForget
	case last.at.Equal(r.judged):
		return r.barred
	}
	r.barred = false
	if !r.judged.After(r.at) { // the connection with the switch
		held := last.at.Sub(r.at)
		if held < autoHeld && now.Sub(last.at) < autoBack {
			r.drops++
			r.barred = held < autoAgain
		} else {
			r.drops = 0
		}
	}
	if now.Sub(r.at) >= autoForget {
		r.drops = 0
	}
	r.barred = r.barred || r.drops >= autoDrops
	r.judged = last.at
	setAutoRun(key, r)
	return r.barred
}

func setAutoRun(key string, r autoRun) {
	if btc.autoRuns == nil {
		btc.autoRuns = map[string]autoRun{}
	}
	btc.autoRuns[key] = r
}

// autoDone notes such a switch; btc is locked.
func autoDone(card, key string, now time.Time) {
	btc.auto[card] = true
	r := btc.autoRuns[key]
	r.at = now
	setAutoRun(key, r)
}

// remembered: BlueZ's memory of the device is right, because the service
// switched it to the level it has in this connection, and that is one it may
// have. A level it only connected at says nothing: BlueZ does not store what
// the device opened.
func remembered(rec btDevice, have, switched string) bool {
	return have == switched && !slices.Contains(rec.Failed, have) && (rec.Codec == "" || rec.Codec == have)
}

// btRule counts how results are judged; it goes up when old ones count for
// less.
const btRule = 3

// migrateBtDevices adapts records of older versions. They made Standard the
// choice after a failure, and a level passed after 20 seconds of sound; such
// a level is tested again. Rule 2 did not make BlueZ forget a level when the
// user chose another one.
func migrateBtDevices(old map[string]btDevice) (map[string]btDevice, bool) {
	m, changed := make(map[string]btDevice, len(old)), false
	for k, d := range old {
		if d.Rule < 2 {
			d.OldProven, d.Proven = d.Proven, nil
			if len(d.Failed) > 0 {
				d.Forget = true
				if d.Codec == "sbc" {
					d.Codec = ""
				}
			}
		}
		if d.Rule < btRule {
			changed = true
			d.Rule = btRule
			d.Forget = d.Forget || d.Codec == "sbc" || slices.Contains(d.Proven, d.Codec)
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
		btc.corrected, btc.auto, btc.switched = map[string]bool{}, map[string]bool{}, map[string]string{}
	}
	btLive.Lock()
	prev := btLive.st
	btLive.Unlock()
	still, moved, events := looks.still()
	waits, unread := false, false
	var soon time.Duration // to look again, 0: at the next change
	var live *btDeviceState
	present := map[string]bool{}
	cards, all := btCards()
	mu.Lock()
	inUse := outs.active
	mu.Unlock()
	// the one in use first: that is the one State shows
	if i := slices.IndexFunc(cards, func(c btCard) bool { return cardAddr(c.name) == inUse }); i > 0 {
		cards[0], cards[i] = cards[i], cards[0]
	}
	for _, card := range cards {
		present[card.name] = true
		since, ok := btc.seen[card.name]
		if !ok {
			newBtCard(card)
			btc.seen[card.name] = time.Now()
			checkLater(btQuick)
			checkLater(btSettle + time.Second)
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
			unread = true
			if _, ok := levelWanted(cardAddr(card.name), time.Now()); ok {
				lookAgain(btRetry)
			}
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
			outputChanged()
		}
		if f := radioFast(c.key); f != "" && c.rec.Fast != f {
			saveBtDevice(c.key, func(d *btDevice) { d.Fast = f })
			c.rec.Fast = f
		}
		pendingSince.Lock()
		pendingLong := pendingSince.long(c.key, c.info.transport == "pending", time.Now())
		pendingSince.Unlock()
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
			if inCall() {
				lookAgain(autoLater)
				continue
			}
			btc.corrected[card.name], btc.auto[card.name] = true, true
			switchLevel(card.name, c, c.leave, "it failed on this device", false)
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
		if c.rec.Forget && age >= btSettle && remembered(c.rec, c.have, btc.switched[card.name]) {
			saveBtDevice(c.key, func(d *btDevice) { d.Forget = false })
		}
		w, ok := levelWanted(c.key, time.Now())
		if !ok {
			look := autoLook{have: c.have, rec: c.rec, rates: c.rates, age: age,
				done: btc.auto[card.name] || btc.corrected[card.name], recovering: recovering(c.key)}
			left := calmIn(c.key, age, still, events)
			look.calm = left <= 0
			to, now := look.next()
			up := to != "" && codecRank(to) < codecRank(c.have)
			if now && up {
				rests, known := deviceRests(card.name, c.info.transport)
				look.plays, unread = !rests, unread || !known
				to, now = look.next()
			}
			if now {
				look.call = inCall()
				if to, now = look.next(); !now {
					lookAgain(autoLater)
				}
			}
			if to == "" && !look.done && len(c.rates) == 0 && age < btWantFor {
				lookAgain(btRetry) // BlueZ has not said yet what it can play
			}
			if up && !now {
				if waits = true; left > 0 && (soon == 0 || left < soon) {
					soon = left
				}
			}
			if !now {
				if shown && up {
					live.Later = to
				} else if shown {
					live.next = to
				}
				continue
			}
			if up {
				before, had := btc.autoRuns[c.key]
				autoDone(card.name, c.key, time.Now())
				if switchLevel(card.name, c, to, "the user's choice for this device", true) {
					if shown {
						live.CodecNow, live.Kbps = to, 0
					}
				} else if btc.missed {
					// something started in the last moment: at the next pause
					delete(btc.auto, card.name)
					if delete(btc.autoRuns, c.key); had {
						btc.autoRuns[c.key] = before
					}
					waits, unread = true, unread || btc.unsure
					if shown {
						live.Later = to
					}
				}
				continue
			}
			autoDone(card.name, c.key, time.Now())
			if codecRank(to) > codecRank(c.have) {
				// BlueZ remembers the wrong level; the switch corrects that
				// too, unless it does not come through
				saveBtDevice(c.key, func(d *btDevice) { d.Forget = true })
			}
			if switchLevel(card.name, c, to, "the user's choice for this device", false) && shown {
				live.CodecNow, live.Kbps = to, 0
			}
			continue
		}
		delete(btc.autoRuns, c.key) // the user acted: begin anew
		switch {
		case w.level == c.have:
			levelDone(c.key, w)
			continue
		case age < btSettle:
			continue
		case connectedLeft(c.key) > 0:
			lookAgain(connectedLeft(c.key) + 100*time.Millisecond)
			continue
		case c.info.transport == "pending" && !pendingLong:
			lookAgain(btPending)
			continue
		case w.level != "sbc" && c.rates[w.level] == 0:
			if err != nil {
				lookAgain(btRetry)
				continue // BlueZ did not answer
			}
			log.Printf("bluetooth music: %s cannot use %s", card.name, w.level)
			saveBtDevice(c.key, func(d *btDevice) { d.Codec = "" })
			levelDone(c.key, w)
			continue
		}
		if inCall() {
			keepWanted(c.key, w, time.Now())
			lookAgain(autoLater)
			continue
		}
		btc.auto[card.name] = true
		done := switchLevel(card.name, c, w.level, "the user's choice", false)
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
	if all != nil {
		// a call takes the card out of music mode but ends no connection
		for card := range btc.auto {
			if !all[card] {
				delete(btc.auto, card)
			}
		}
		for card := range btc.switched {
			if !all[card] {
				delete(btc.switched, card)
			}
		}
	}
	if all == nil && anyWanted(time.Now()) {
		lookAgain(btRetry)
	}
	if unread = unread || all == nil; !unread {
		btc.unread = 0
	} else if btc.unread++; (waits || levelWaits.Load()) && btc.unread <= 5 {
		waits, soon = true, btRetry // no answer this time: it still waits
		if live == nil {
			live = prev
		}
	}
	btLive.Lock()
	btLive.st = live
	btLive.Unlock()
	levelWaits.Store(waits)
	if _, now, _ := looks.still(); waits && soon <= 0 && !now.Equal(moved) {
		soon = btPause // it changed while this looked
	}
	if waits && soon > 0 {
		levelLook(soon)
	}
}

// ---------- waiting for a pause ----------

const btPending = 2 * time.Second // how long the music channel takes to start

var (
	levelWaits atomic.Bool // a switch up waits for a pause
	levelTimer struct {
		sync.Mutex
		t *time.Timer
	}
)

// levelNews takes every line of `pactl subscribe`: while a switch waits, a
// change that stays the last one for btPause is a pause, or the start of a
// song; that is looked at once then. That asks for the level and BlueZ, but not
// for the streams while music plays, and nothing is asked meanwhile.
func levelNews(line string) {
	if k := eventKind(line); levelWaits.Load() && k != "" && k != "source-outputs" {
		levelLook(btPause)
	}
}

func levelLook(in time.Duration) {
	levelTimer.Lock()
	defer levelTimer.Unlock()
	if levelTimer.t != nil {
		levelTimer.t.Stop()
	}
	levelTimer.t = checkLater(in + 100*time.Millisecond)
}

// connectedLeft: how long until the device is connected for btCalm.
func connectedLeft(addr string) time.Duration {
	d, ok := liveBluez.connectedFor(addr, time.Now())
	if !ok {
		return 0
	}
	return max(0, btCalm-d)
}

// calmIn: how long until a switch up may be made if nothing changes. Without
// the events nobody knows whether something changed.
func calmIn(addr string, age, still time.Duration, events bool) time.Duration {
	if !events {
		return btPause
	}
	return max(btCalm-age, btPause-still, connectedLeft(addr), 0)
}

// deviceRests: nothing plays to the device and its music channel sleeps.
// BlueZ is asked first, so the sound service is asked nothing while music
// plays.
func deviceRests(card, transport string) (rests, known bool) {
	if transport == "active" || transport == "pending" || looks.waits() {
		return false, true // when nothing plays, the regular look tells (soundlook.go)
	}
	out, err := looks.list("cards")
	if err != nil {
		return false, false
	}
	sinksOut, err := looks.list("sinks")
	if err != nil {
		return false, false
	}
	insOut, err := looks.list("sink-inputs")
	if err != nil {
		return false, false
	}
	ins := parseInputs(insOut)
	if slices.ContainsFunc(ins, func(in input) bool { return !in.corked && !isEqStream(in) && eqGroups[in.props["policy.group"]] }) {
		return false, true // also on another output: a switch would disturb it
	}
	v := viewBtCard(card, parseCards(out), sinksOut, ins)
	return v.present && !v.call && !v.player, true
}

// newBtCard looks at a card that just appeared. The device may hang again at
// a level that failed on it, and an untested one that the user did not choose
// is best left before anything plays; btc is locked.
func newBtCard(card btCard) {
	addr := cardAddr(card.name)
	key := addr
	if addr == "" {
		key = card.name
	}
	rec := btDeviceRecord(key)
	if !btc.auto[card.name] && autoBarred(key, time.Now()) {
		btc.auto[card.name] = true
	}
	var was, dst string // the last level it had to leave, and where to
	needed, ok := quickFix(liveFixOps(card.name), func(have string) string {
		to := leaveFor(have, rec)
		if to == "" && needsTrial(rec, have) && !btc.auto[card.name] {
			to = choiceLevel(have, rec, nil)
		}
		if to != "" && inCall() {
			to = "" // the regular look takes care of it
		}
		if to != "" {
			was, dst = have, to
		}
		return to
	})
	if !needed {
		if c, _ := readBtCard(card); c.key != "" && needsTrial(c.rec, c.have) {
			// it may hang before the first regular look
			setTrial(c.key, c.have)
			beginTrial(card.name, c.key, c.name, c.have, c.info.adapter, false, false)
		}
		return
	}
	btc.corrected[card.name], btc.auto[card.name] = true, true
	failed := slices.Contains(rec.Failed, was)
	if !failed {
		autoDone(card.name, key, time.Now())
		saveBtDevice(key, func(d *btDevice) { d.Forget = true })
	}
	switch {
	case ok:
		btc.switched[card.name] = dst
		log.Printf("bluetooth music: %s connected at %s, which %s: moved to %s", card.name, was,
			map[bool]string{true: "failed on it", false: "the user did not choose"}[failed], dst)
	case failed:
		levelFailed(card.name, key, card.desc, was, "it could not be moved to another level")
		return
	default:
		log.Printf("bluetooth music: %s could not be moved from %s to %s", card.name, was, dst)
	}
	startRecover(key, card.desc) // looks after it until the music channel stands
}

// switchLevel makes one switch; btc is locked. False: the device did not
// take the level, or it was not tried (missed): with idle only while nothing
// plays.
func switchLevel(card string, c btCardState, level, why string, idle bool) bool {
	btc.missed, btc.unsure = false, false
	onTrial := needsTrial(c.rec, level)
	if onTrial {
		setTrial(c.key, level) // before the switch: it may be the last thing that works
	}
	// the switch recreates the card's sink: keep the music playing
	err := parkAndSwitch(card, idle, func() error { return switchCodec(card, level) })
	if errors.Is(err, errPlays) {
		btc.missed, btc.unsure = true, errors.Is(err, errNotKnown)
		if onTrial {
			setTrial(c.key, "")
		}
		return false
	}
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
		if level == "sbc" || c.leave != "" || !onTrial {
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
	btc.switched[card] = level
	if !onTrial {
		setTrial(c.key, "") // of the level it left
	}
	// settle again before anything else, then look again
	defer func() {
		btc.seen[card] = time.Now()
		checkLater(btQuick)
		checkLater(btSettle + time.Second)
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
// sbc_xq_453 or sbc_xq_552; "" takes the choice back, and
// after a failure the best level that passed is used then.
// The device is switched to it now, and once at every connection at another
// level. The levels it refused and the failure of the chosen level are
// forgotten, so choosing is always a new try. The notification after the
// first switch to SBC XQ calls it with "sbc".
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
		if codec != "" {
			// BlueZ may remember another level, also when this one plays
			// now; a switch in this connection corrects that (remembered)
			d.Forget = true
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
