package main

// Bluetooth music quality: Sailfish plays A2DP with plain SBC (about 330
// kbit/s). PulseAudio also offers SBC XQ, the same codec in dual channel
// mode with a higher bitpool (453 or 552 kbit/s), but never selects it.
//
// The level belongs to one device (by its Bluetooth address). It changes when
// the user taps another one. A new device plays what it connected with, which
// is Standard. A device that connected at another level than the chosen one is
// switched to it once in that connection, if that level has worked on it, and
// away from one that failed in an earlier one (autoLevel); that waits longer
// than a tap.
//
// A switch closes the device's music channel and opens another. Devices, BlueZ
// and the sound service take that badly in the middle of something, so it is
// made only when
//   - the device is connected and in music mode for btCalm,
//   - BlueZ calls its music channel idle, looked at once more right before,
//   - nothing plays, and no stream, output, card or route has changed for
//     btPause, and there is no call.
// Until then the app says that it comes at the next pause. It is sent once.
// Whatever comes of it, nothing else is sent to the device: no second try, no
// profile, no disconnect and no connect. If it did not work the user is told
// what to do.
//
// BlueZ opens the last format again when the phone connects a device, but
// it stores only a format the phone opened: a device that connects by itself
// picks its own, and that changes nothing in BlueZ's memory. So a device can
// come back at another level than the chosen one, either way; the app says so.
// A level that has not passed on the device, or is not wanted any more, BlueZ is
// made to forget while the device is away (btforget.go), so that it is not
// opened at all.
//
// What a device can use is found out in two steps, without a list:
//   - A level is offered only if the device's own SBC capabilities, read
//     from BlueZ, allow it and it is better there than the one below it (the
//     device's highest bitpool may make two levels equal).
//   - That a device allows a level does not mean that it can play it. A
//     level is on trial when the user chooses it (see bttrial.go). An A2DP
//     sink has to take 512 kbit/s; the app warns before a level above that
//     until it has passed.

import (
	"context"
	"errors"
	"log"
	"maps"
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
	// so long the device is connected before a switch
	btCalm = 10 * time.Second
	// A pause: no stream, output, card or route has changed for so long and
	// nothing plays. Longer than from one song to the next, and than the
	// sound service takes to stop an idle channel, so the switch does not
	// meet that; a moment longer than looksQuiet, so a stream that changed is
	// known.
	btPause = looksQuiet + time.Second
	// the same without a tap: nobody waits for it, so there is no hurry
	autoCalm  = time.Minute
	autoPause = 20 * time.Second
	btRetry   = 10 * time.Second // look again after BlueZ gave no answer
	btPending = 2 * time.Second  // how long a music channel takes to start
	callLater = 30 * time.Second // look again whether the call is over
)

var btSettle = 6 * time.Second // how long a switch may take to come through

var btc struct {
	sync.Mutex
	seen     map[string]time.Time // card -> since when it is in A2DP mode
	again    time.Time            // when lookAgain looks
	switched map[string]string    // card -> the level the service switched it to in this connection
	stepped  map[string]time.Time // address -> nothing is switched without a tap in connections that began before
	trials   map[string]*btTrial  // card -> the level it is trying out
	judged   map[string]string    // card -> the level that passed in this connection
	unread   int                  // looks in a row without an answer about a device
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
	Level    string `json:"level"`  // the level the user tapped, else codecNow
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
	// the level the user tapped, which comes at the next pause
	Later string `json:"later,omitempty"`
	// it comes without a tap, in a longer pause
	Auto bool `json:"auto,omitempty"`
	auto string
}

// btLevel is a level on one device. State: "" nothing to say, "proven",
// "testing", "maybe" (not proven, and more than a device has to take),
// "noise" (listed as playing it as noise) or "failed".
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

// show fills in what changes between two checks: the user's choice, and the
// one that waits for a pause, "" for none.
func (b *btDeviceState) show(choice, waits string) {
	b.Choice, b.Level, b.Later, b.Auto = choice, b.CodecNow, "", false
	if waits == "" && b.auto != "" {
		waits, b.Auto = b.auto, true
	}
	if waits != "" && waits != b.CodecNow {
		b.Level, b.Later = waits, waits
	} else if choice != "" && choice != b.CodecNow && b.Reason == "" {
		b.Reason = "reconnected"
	}
}

// btDevice is what the service keeps per Bluetooth device, by address.
type btDevice struct {
	Name  string `json:"name,omitempty"`
	Codec string `json:"codec,omitempty"` // the user's choice, "" for none
	// the last level the user chose, if it failed: there is no choice now
	FailedChoice string `json:"failedChoice,omitempty"`

	Told   bool     `json:"told,omitempty"`   // the SBC XQ notification was shown
	Failed []string `json:"failed,omitempty"` // levels that did not work, until chosen again
	Proven []string `json:"proven,omitempty"` // levels that passed the trial
	Trial  string   `json:"trial,omitempty"`  // the level it is trying out
	Forget bool     `json:"forget,omitempty"` // BlueZ may still open a level it must not (see btforget.go)
	Rule   int      `json:"rule,omitempty"`   // the btRule its results were judged by
	Fast   string   `json:"fast,omitempty"`   // its radio has the 3 Mbit/s mode: yes or no, "" unknown
	// from before rule 4: levels the sound service did not switch to
	Refused []string `json:"refused,omitempty"`
}

// wanted holds the levels the user tapped that are still to be switched to, by
// device. A wish ends with the connection, so that it does not surprise the
// user at a later one.
var wanted struct {
	sync.Mutex
	m map[string]string
}

func wantLevel(key, level string) {
	wanted.Lock()
	defer wanted.Unlock()
	if wanted.m == nil {
		wanted.m = map[string]string{}
	}
	if delete(wanted.m, key); level != "" {
		wanted.m[key] = level
	}
}

func levelWanted(key string) string {
	wanted.Lock()
	defer wanted.Unlock()
	return wanted.m[key]
}

// levelDone: this wish was carried out, or cannot be; a newer one stays.
func levelDone(key, level string) {
	wanted.Lock()
	defer wanted.Unlock()
	if wanted.m[key] == level {
		delete(wanted.m, key)
	}
}

// onlyWanted forgets the wishes for the devices that are not connected.
func onlyWanted(here func(key string) bool) {
	wanted.Lock()
	defer wanted.Unlock()
	maps.DeleteFunc(wanted.m, func(key, _ string) bool { return !here(key) })
}

func anyWanted() bool {
	wanted.Lock()
	defer wanted.Unlock()
	return len(wanted.m) > 0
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

// checkLater is replaced in tests, so that none looks into the next one.
var checkLater func(time.Duration) *time.Timer

func init() {
	checkLater = func(d time.Duration) *time.Timer { return after(d, checkBtCodec) }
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

// autoLevel: where a device goes without a tap, "" nowhere: to the chosen level
// that has worked on it, or to Standard from that one if it failed since. A
// device the user never chose a level for is never switched.
func autoLevel(have string, rec btDevice, rates map[string]int) string {
	to := rec.Codec
	if to == "" && rec.FailedChoice == have && slices.Contains(rec.Failed, have) {
		to = "sbc"
	}
	if to == have || to != "sbc" && (rates[to] == 0 || needsTrial(rec, to) || slices.Contains(rec.Failed, to)) {
		return ""
	}
	return to
}

// tooEarly: the device may have to go to its choice, but no answer tells yet what
// it can take: then it is asked again, in the first minutes of a connection.
func tooEarly(addr string, rec btDevice, have string) bool {
	d, ok := liveBluez.connectedFor(addr, time.Now())
	return ok && d < 2*autoCalm && mayStep(addr) && rec.Codec != "" && rec.Codec != have
}

// noStep: nothing is switched without a tap any more until the device connects
// again; btc is locked.
func noStep(addr string) {
	if btc.stepped == nil {
		btc.stepped = map[string]time.Time{}
	}
	btc.stepped[addr] = time.Now()
}

// mayStep: BlueZ told of the beginning of this connection, and nothing has
// happened in it. One from before this service started is not known.
func mayStep(addr string) bool {
	now := time.Now()
	d, ok := liveBluez.connectedFor(addr, now)
	return ok && now.Add(-d).After(btc.stepped[addr])
}

// remembered: BlueZ's memory of the device is right, because the service
// switched it to the level it has in this connection, and that one works and is
// wanted. A level it only connected at says nothing: BlueZ does not store what
// the device opened.
func remembered(rec btDevice, have, switched string) bool {
	return have == switched && !needsTrial(rec, have) && !slices.Contains(rec.Failed, have) && (rec.Codec == "" || rec.Codec == have)
}

// btRule counts how results are judged; it goes up when old ones count for
// less.
const btRule = 4

// migrateBtDevices adapts records of older versions. They made Standard the
// choice after a failure, and a level passed after 20 seconds of sound; such
// a level is tested again. Rule 2 did not make BlueZ forget a level when the
// user chose another one. Up to rule 3 a refused level was not a failed one.
func migrateBtDevices(old map[string]btDevice) (map[string]btDevice, bool) {
	m, changed := make(map[string]btDevice, len(old)), false
	for k, d := range old {
		if n := cleanName(d.Name); n != d.Name {
			d.Name, changed = n, true
		}
		if d.Rule < 2 {
			d.Proven = nil
			if len(d.Failed)+len(d.Refused) > 0 {
				d.Forget = true
				if d.Codec == "sbc" {
					d.Codec = ""
				}
			}
		}
		if d.Rule < btRule {
			changed = true
			d.Rule = btRule
			for _, l := range d.Refused {
				d.Failed = with(d.Failed, l)
			}
			d.Refused = nil
			d.Forget = d.Forget || d.Codec == "sbc" || slices.Contains(d.Proven, d.Codec)
		}
		m[k] = d
	}
	return m, changed
}

// btDeviceRecord returns the record of a device. Its lists are never changed in
// place (with, without).
func btDeviceRecord(addr string) btDevice {
	mu.Lock()
	defer mu.Unlock()
	return cur.BtDevices[addr]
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
		c.name = cleanName(c.match)
	}
	c.rec = btDeviceRecord(c.key)
	c.rates = levelRates(c.info.caps, c.info.conf.freq)
	c.levels = levelStates(c.rates, c.rec, c.have, quirkNo(loadQuirks(quirkPaths...), "sbc-xq", c.match, addr))
	switch {
	case len(c.info.caps) == 0:
		c.why = "unknown"
	case len(c.rates) < 2:
		c.why = "unsupported"
	}
	return c, err
}

// btQualityOn: a level may be chosen and tried out. Not where a switch could not
// keep the music (limited): no device is asked for its level or switched then,
// and the equalizer does not need it.
func btQualityOn() bool { return !limited.Load() }

// dropQuality ends what is under way: a level that waits, and the trials. That
// BlueZ has to forget a level stays noted (btforget.go). btc is locked.
func dropQuality() {
	onlyWanted(func(string) bool { return false })
	for card, t := range btc.trials {
		endTrial(card)
		setTrial(t.key, "")
	}
	btc.seen, btc.switched, btc.judged = nil, nil, nil
	levelWaits.Store(false)
	btLive.Lock()
	btLive.st = nil
	btLive.Unlock()
}

// checkBtCodec runs on card events, when the user changes a level, and when a
// pause may have come.
func checkBtCodec() {
	btc.Lock()
	defer btc.Unlock()
	if !btQualityOn() {
		dropQuality()
		return
	}
	if btc.seen == nil {
		btc.seen = map[string]time.Time{}
	}
	if btc.switched == nil {
		btc.switched = map[string]string{}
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
			btc.seen[card.name] = time.Now()
			checkLater(btQuick)
			continue
		}
		age := time.Since(since)
		if age < btQuick {
			if live == nil && prev != nil && prev.card == card.name {
				live = prev // settling after a switch: keep showing it
			}
			continue
		}
		c, err := readBtCard(card)
		if c.key == "" {
			unread = true
			if a := cardAddr(card.name); levelWanted(a) != "" || tooEarly(a, btDeviceRecord(a), "") {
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
		if c.have != "sbc" && btc.trials[card.name] == nil && btc.judged[card.name] != c.have && !slices.Contains(c.rec.Failed, c.have) {
			// BlueZ connected it at this level
			unproven := needsTrial(c.rec, c.have)
			if unproven {
				setTrial(c.key, c.have)
			}
			beginTrial(card.name, c.key, c.name, c.have, c.info.adapter, !unproven)
		}
		if c.rec.Forget && remembered(c.rec, c.have, btc.switched[card.name]) {
			saveBtDevice(c.key, func(d *btDevice) { d.Forget = false })
		}
		to, calm, pause := levelWanted(c.key), btCalm, btPause
		tapped := to != ""
		if !tapped && mayStep(c.key) {
			to, calm, pause = autoLevel(c.have, c.rec, c.rates), autoCalm, autoPause
			if to == "" && c.rec.Codec != "" && c.rec.Codec != c.have && (err != nil || len(c.rates) == 0) {
				unread = true // one that waited still does
				if tooEarly(c.key, c.rec, c.have) {
					lookAgain(btRetry)
				}
				if shown && prev != nil && prev.card == card.name {
					live.auto = prev.auto
				}
				continue
			}
			if shown {
				live.auto = to
			}
		}
		switch {
		case to == "":
			continue
		case to == c.have:
			levelDone(c.key, to)
			continue
		case to != "sbc" && c.rates[to] == 0:
			if err != nil || len(c.rates) == 0 {
				lookAgain(btRetry)
				continue // BlueZ did not answer, or has not read the device yet
			}
			log.Printf("bluetooth music: %s cannot use %s", card.name, to)
			saveBtDevice(c.key, func(d *btDevice) { d.Codec = "" })
			levelDone(c.key, to)
			continue
		}
		left := calmIn(c.key, age, still, events, calm, pause)
		if left <= 0 && c.info.transport != "idle" && c.info.transport != "active" {
			left = btRetry // it is starting, or not known: no event will tell
		}
		if left <= 0 {
			rests, known := deviceRests(card.name, c.info.transport)
			unread = unread || !known
			switch {
			case rests && inCall():
				left = callLater
			case rests:
				tried, known := switchLevel(card.name, c, to, tapped)
				unread = unread || !known
				left = btRetry // something began, perhaps without an event
				if tried {
					levelDone(c.key, to)
					noStep(c.key)
					if shown {
						live.auto = ""
					}
					if shown && btc.switched[card.name] == to {
						live.CodecNow, live.Kbps = to, 0
					}
					continue
				}
			case c.info.transport == "idle" && looks.waits():
				left = btRetry // a stream that changed is not known yet, and something else may settle it unseen
			}
		}
		if waits = true; left > 0 && (soon == 0 || left < soon) {
			soon = left
		}
	}
	// devices that are gone or left music mode begin anew when back
	for card := range btc.seen {
		if !present[card] {
			delete(btc.seen, card)
			delete(btc.judged, card)
		}
	}
	if all != nil {
		// a call takes the card out of music mode but ends no connection
		maps.DeleteFunc(btc.switched, func(card, _ string) bool { return !all[card] })
		onlyWanted(func(key string) bool { return all[cardOf(key)] })
	} else if anyWanted() {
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

var (
	levelWaits atomic.Bool // a switch waits for a pause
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

// connectedLeft: how long until the device is connected for so long.
func connectedLeft(addr string, calm time.Duration) time.Duration {
	d, ok := liveBluez.connectedFor(addr, time.Now())
	if !ok {
		return 0
	}
	return max(0, calm-d)
}

// calmIn: how long until a switch may be made if nothing changes. Without
// the events nobody knows whether something changed.
func calmIn(addr string, age, still time.Duration, events bool, calm, pause time.Duration) time.Duration {
	if !events {
		return pause
	}
	return max(calm-age, pause-still, connectedLeft(addr, calm), 0)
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

// switchLevel makes one switch; btc is locked. tried false: it was not made,
// because something plays or, known false, that is not known.
func switchLevel(card string, c btCardState, level string, tapped bool) (tried, known bool) {
	run := soundRunID()
	// the switch makes the card's sink anew: keep the streams on it alive
	err := parkAndSwitch(card, true, func() error {
		// the last look: nothing may have begun on the device meanwhile
		if info, err := bluez.lookup(c.key); err != nil {
			return errNotKnown
		} else if info.transport != "idle" {
			return errPlays
		} else if !btQualityOn() {
			return errPlays // limited meanwhile
		} else if !tapped && (levelWanted(c.key) != "" || btDeviceRecord(c.key).Codec != c.rec.Codec) {
			return errPlays // the user has chosen meanwhile: that one comes
		}
		tried = true
		// before the switch: it may be the last thing that works
		saveBtDevice(c.key, func(d *btDevice) { d.Forget = true })
		if needsTrial(c.rec, level) {
			setTrial(c.key, level)
		} else {
			setTrial(c.key, "") // of the level it leaves
		}
		log.Printf("bluetooth music: %s: switching from %s to %s, tapped: %v", card, c.have, level, tapped)
		return switchCodec(card, level)
	})
	if !tried {
		return false, !errors.Is(err, errNotKnown)
	}
	// It answers before the device has agreed; and a sound service that hangs
	// may still make the switch, although the call was cut off.
	if err == nil || cutOff(err) {
		if waitCodec(card, level, btSettle) {
			err = nil
		} else if err == nil {
			err = errors.New("it did not come through")
		}
	}
	if err != nil {
		levelFailed(card, c.key, c.name, level, run, "the switch to it: "+err.Error())
		return true, true
	}
	log.Printf("bluetooth music: %s is at %s", card, level)
	btc.switched[card] = level
	btc.seen[card] = time.Now() // look again when it has settled
	checkLater(btQuick)
	if level == "sbc" {
		endTrial(card)
		return true, true
	}
	beginTrial(card, c.key, c.name, level, c.info.adapter, !needsTrial(c.rec, level))
	if !c.rec.Told && cardAddr(card) != "" {
		if err := notifyXQ(c.key, c.name); err != nil {
			log.Printf("bluetooth music: notification: %v", err)
		} else {
			saveBtDevice(c.key, func(d *btDevice) { d.Told = true })
		}
	}
	return true, true
}

// SetBtDeviceCodec is the user's choice for one Bluetooth device: sbc,
// sbc_xq_453 or sbc_xq_552; "" takes the choice back.
// The device is switched to it at the next pause of this connection. The failure
// of the chosen level is forgotten, so choosing is always a new try. The
// notification after the first switch to SBC XQ calls it with "sbc".
func (api) SetBtDeviceCodec(addr, codec string) *dbus.Error {
	a := normBtAddr(addr)
	if !reBtAddr.MatchString(a) {
		return dbus.MakeFailedError(errors.New("not a Bluetooth address: " + addr))
	}
	if codec != "" && codecRank(codec) < 0 {
		return dbus.MakeFailedError(errors.New("unknown level: " + codec))
	}
	if !btQualityOn() {
		return dbus.MakeFailedError(errors.New("the Bluetooth quality cannot be chosen in this sound service"))
	}
	err := updateBtDevice(a, func(d *btDevice) {
		d.Codec, d.FailedChoice = codec, ""
		d.Failed = without(d.Failed, codec)
		if codec != "" {
			// BlueZ may remember another level, also when this one plays
			// now; a switch in this connection corrects that (remembered)
			d.Forget = true
		}
	})
	wantLevel(a, codec)
	beside(checkBtCodec)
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
