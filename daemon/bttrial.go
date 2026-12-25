package main

// A higher Bluetooth music level is on trial for a device until sound has
// really played at it. Some earbuds agree to SBC XQ (and list it among
// their capabilities) but then never start playing: the switch succeeds,
// the first player waits for a transport that does not start, and the
// earbuds drop the connection. Nothing says so beforehand, and BlueZ
// connects a device with the last level it used, so without a record the
// next connection is silent too.
//
// The trial begins with the switch, or with the first connection seen at a
// higher level that never passed one. It
//   - passes after trialSound of a player playing while the Bluetooth
//     adapter really sends about as much as the level needs (a device may
//     report a ready transport and then take no data); where the adapter's
//     counter cannot be read, after trialBlind of playing;
//   - fails when a player waits trialStall for the transport or for the
//     data to flow, when the device goes away while a player wants to
//     play, or within trialSoon after our switch;
//   - also fails when the device stays connected but loses its music mode;
//   - ends undecided when the device goes away without having been used, or
//     while the sound was flowing, or when another output takes over.
//
// A level that passed is still watched once per connection, because what
// worked with both earbuds may not work with one; then only silence counts
// as a failure, after trialStallProven.
//
// A failed level is kept in the device's record (Failed) until the user
// chooses that very level for the device again: the device goes back to
// Standard, not to the next lower level, because every failure costs the
// user a silent, maybe hanging device. The running trial is in the record
// too (Trial), so one that the service did not survive counts as failed.

import (
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	trialSound = 20 * time.Second // sound this long: the level works
	trialBlind = time.Minute      // the same without the adapter's counter
	trialStall = 5 * time.Second  // a player waits this long: it does not
	// the same for a level that worked before
	trialStallProven = 15 * time.Second

	trialSoon = 30 * time.Second // a drop this soon after our switch is its doing
	trialGap  = 10 * time.Second // looks further apart do not count as sound
	trialLook = 2 * time.Second  // how often to look while a player plays

	btQuick   = 2 * time.Second  // before correcting a level that is too high
	btHoldMax = 10 * time.Second // the longest the equalizer waits for that
)

// trialView is what one look at the sound service says about a device.
type trialView struct {
	present bool // its card is there and not off
	call    bool // it is in its call profile
	player  bool // a player that is not paused plays to it
	running bool // its sink runs, so its transport has started
	linked  bool // without music mode only: BlueZ still has the device connected
	channel bool // and its music channel still exists
	txOK    bool // the adapter's counter was read
	tx      int64
}

// levelKbps is the bitrate of the levels that need a trial.
var levelKbps = map[string]int64{"sbc_xq_552": 552, "sbc_xq_453": 453}

// carefulKbps: a level above this must prove itself on a device before it
// is used there without the user's choice. A headset hung at 552 kbit/s and
// played at 453; the cause is not known. (512 is given as the old A2DP limit
// for two channels.)
const carefulKbps = 512

var reSinkState = regexp.MustCompile(`(?m)^\s+State: (\S+)`)

// sinkState reads the state of a sink from `pactl list sinks`.
func sinkState(sinksOut, name string) string {
	for _, blk := range strings.Split(sinksOut, "Sink #") {
		if strings.Contains(blk, "Name: "+name+"\n") {
			if m := reSinkState.FindStringSubmatch(blk); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

func viewBtCard(card string, cards []cardInfo, sinksOut string, ins []input) trialView {
	var v trialView
	for _, c := range cards {
		if c.name == card {
			v.present = c.active != "off"
			v.call = c.active == "handsfree_head_unit" || c.active == "headset_head_unit"
		}
	}
	sk := parseSinks(sinksOut)
	bt, ok := btSinkOf(sk, card)
	if !v.present || v.call || !ok {
		return v
	}
	v.running = sinkState(sinksOut, bt.name) == "RUNNING"
	onBt := map[string]bool{bt.idx: true}
	for _, s := range sk {
		if s.master == bt.name {
			onBt[s.idx] = true
		}
	}
	for _, in := range ins {
		if onBt[in.sink] && !in.corked && !isEqStream(in) {
			v.player = true
		}
	}
	return v
}

type trialResult string

const (
	trialOpen   trialResult = "open"
	trialPassed trialResult = "passed"
	trialFailed trialResult = "failed"
	trialEnded  trialResult = "ended"
)

type btTrial struct {
	key, name, level string
	switched         bool // began with our switch
	proven           bool // the level passed a trial before
	flows            bool // at the last look the data went out as it should
	adapter          int  // the number of its Bluetooth adapter, -1 unknown
	since, last      time.Time
	stall            time.Time // since when a player waits, zero: none does
	flowed           time.Duration
	before           trialView // the last look
	kbps             int64     // sent between the last two looks, -1 unknown
	lastKbps         int64     // the last known rate, for the log
	why              string    // of a failure, for the log
}

func newTrial(key, name, level string, switched bool, now time.Time) *btTrial {
	return &btTrial{key: key, name: name, level: level, switched: switched, since: now, last: now, kbps: -1}
}

// see takes one look into account.
func (t *btTrial) see(v trialView, now time.Time) trialResult {
	gap, before := now.Sub(t.last), t.before
	since, flowed := t.last, t.flows
	t.last, t.before, t.kbps, t.flows = now, v, -1, false
	if v.call {
		t.stall = time.Time{}
		return trialOpen
	}
	if !v.present && v.channel {
		return trialEnded // the phone plays to another device: nothing learned
	}
	if !v.present && v.linked {
		// a device that is put away may lose its music mode first
		t.why = "the device lost its music mode but stayed connected"
		return t.stalled(now, now)
	}
	if !v.present {
		soon := t.switched && now.Sub(t.since) < trialSoon
		if !t.proven && (soon || before.player && !flowed) {
			t.why = "the device dropped the connection or its music mode"
			return trialFailed
		}
		return trialEnded
	}
	if !v.player {
		t.stall = time.Time{}
		return trialOpen
	}
	if !v.running {
		t.why = "the transport did not start"
		return t.stalled(now, now)
	}
	if !before.player || !before.running || gap <= 0 {
		t.stall = time.Time{}
		return trialOpen // playing began: judge from the next look on
	}
	need := trialBlind
	if v.txOK && before.txOK {
		need = trialSound
		t.kbps = (v.tx - before.tx) * 8 / gap.Milliseconds()
		t.lastKbps = t.kbps
		if t.kbps < levelKbps[t.level]/5 {
			t.why = "the transport started but the device took no data"
			return t.stalled(since, now)
		}
		if t.kbps < levelKbps[t.level]*3/5 {
			t.stall = time.Time{}
			return trialOpen // it stutters: neither
		}
		t.flows = true
	}
	t.stall = time.Time{}
	if gap <= trialGap {
		t.flowed += gap
	}
	if t.flowed >= need {
		return trialPassed
	}
	return trialOpen
}

// stalled: a player waits, since at least from.
func (t *btTrial) stalled(from, now time.Time) trialResult {
	if t.stall.IsZero() {
		t.stall = from
	}
	limit := trialStall
	if t.proven {
		limit = trialStallProven
	}
	if now.Sub(t.stall) >= limit {
		return trialFailed
	}
	return trialOpen
}

// suspect: if the service stops now, the trial stays in the record and
// counts as failed at the next start.
func (t *btTrial) suspect(now time.Time) bool {
	return !t.proven && (!t.stall.IsZero() || t.switched && now.Sub(t.since) < trialSoon)
}

// ---------- the device's record ----------

func without(l []string, x string) []string {
	return slices.DeleteFunc(slices.Clone(l), func(y string) bool { return y == x })
}

func with(l []string, x string) []string {
	if slices.Contains(l, x) {
		return l
	}
	return append(slices.Clone(l), x)
}

func saveBtDevice(key string, fn func(*btDevice)) {
	if err := updateBtDevice(key, fn); err != nil {
		log.Printf("settings: %v", err)
	}
}

// needsTrial: a level above Standard that never passed one on this device.
func needsTrial(d btDevice, level string) bool {
	r := codecRank(level)
	return r >= 0 && level != "sbc" && !slices.Contains(d.Proven, level)
}

func setTrial(key, level string) {
	if btDeviceRecord(key).Trial == level {
		return
	}
	saveBtDevice(key, func(d *btDevice) { d.Trial = level })
}

func passLevel(key, level string) {
	saveBtDevice(key, func(d *btDevice) {
		d.Trial, d.Proven, d.Failed = "", with(d.Proven, level), without(d.Failed, level)
	})
}

// failLevel records a failure and says whether it is a new one. Standard
// becomes the device's own level: the app shows what plays, and the higher
// level can be chosen again.
func failLevel(key, level string) bool {
	isNew := !slices.Contains(btDeviceRecord(key).Failed, level)
	saveBtDevice(key, func(d *btDevice) {
		d.Trial, d.Proven, d.Failed = "", without(d.Proven, level), with(d.Failed, level)
		d.Codec = "sbc"
	})
	return isNew
}

// failOpenTrials runs when the service starts: the trials still in the
// records are ones it did not survive (the user may have restarted the
// phone because there was no sound).
func failOpenTrials() {
	mu.Lock()
	open := map[string]string{}
	for k, d := range cur.BtDevices {
		if d.Trial != "" {
			open[k] = d.Trial
		}
	}
	mu.Unlock()
	for k, level := range open {
		log.Printf("bluetooth music: the trial of %s was cut short, that device stays at Standard", level)
		failLevel(k, level)
	}
}

// ---------- correcting a level that is too high ----------

// settleWait: how long a card must have been in music mode before its
// level is switched. Going up can wait; a level that is too high is
// corrected as soon as the transport stands, before a player starts it,
// but only once per connection.
func settleWait(have, target, transport string, corrected bool) time.Duration {
	if !corrected && transport != "pending" && codecRank(have) >= 0 && codecRank(target) > codecRank(have) {
		return btQuick
	}
	return btSettle
}

// btHold: since when the equalizer waits for a Bluetooth sink's level to
// be corrected. Its own stream would start the transport at the old level.
type btHold map[string]time.Time

func (h btHold) wait(sink, have, target string, now time.Time) bool {
	if codecRank(have) < 0 || codecRank(target) <= codecRank(have) {
		delete(h, sink)
		return false
	}
	since, ok := h[sink]
	if !ok {
		h[sink], since = now, now
	}
	return now.Sub(since) < btHoldMax
}

// strayBtEqs: Bluetooth equalizers whose own stream is not on the
// headphones they are for although those are connected (a switch that lost
// them left it on the phone's output): stream -> the sink it belongs on.
func strayBtEqs(sk []sinkInfo, ins []input) map[string]string {
	res := map[string]string{}
	for _, s := range sk {
		if !strings.HasPrefix(s.name, btPrefix) || s.module == "" {
			continue
		}
		bt, ok := btSinkOf(sk, "bluez_card."+strings.TrimPrefix(btEqBase(s.name), btPrefix))
		if !ok {
			continue
		}
		for _, in := range ins {
			if in.module == s.module && isEqStream(in) && in.sink != bt.idx {
				res[in.id] = bt.name
			}
		}
	}
	return res
}

// ---------- live ----------

var (
	trialWake   atomic.Bool // something changed: look again
	trialActive atomic.Bool // a trial is open
	trialPlays  atomic.Bool // with a player playing: look regularly
)

// beginTrial starts a trial; btc is locked.
func beginTrial(card, key, name, level string, adapter int, switched, proven bool) {
	if btc.trials == nil {
		btc.trials = map[string]*btTrial{}
	}
	t := newTrial(key, name, level, switched, time.Now())
	t.adapter, t.proven = adapter, proven
	btc.trials[card] = t
	trialActive.Store(true)
	trialWake.Store(true)
}

// endTrial forgets the running trial of a card; btc is locked.
func endTrial(card string) {
	delete(btc.trials, card)
	trialActive.Store(len(btc.trials) > 0)
}

// levelFailed records the failure and tells the user once; btc is locked.
func levelFailed(card, key, name, level, why string) {
	endTrial(card)
	isNew := failLevel(key, level)
	startRecover(key, name) // it may hang now, or have lost its music channel
	log.Printf("bluetooth music: %s failed at %s: %s; back to Standard", card, level, why)
	if isNew {
		go func() {
			if err := notifyFailed(name); err != nil {
				log.Printf("bluetooth music: notification: %v", err)
			}
		}()
	}
}

// checkBtTrials takes a look at the devices on trial.
func checkBtTrials() {
	btc.Lock()
	defer btc.Unlock()
	if len(btc.trials) == 0 {
		return
	}
	cardsOut, err := pactl("list", "cards")
	if err != nil {
		return // the sound service is busy or gone: no verdict
	}
	sinksOut, err := pactl("list", "sinks")
	if err != nil {
		return
	}
	insOut, err := pactl("list", "sink-inputs")
	if err != nil {
		return
	}
	cards, ins, now, plays := parseCards(cardsOut), parseInputs(insOut), time.Now(), false
	for card, t := range btc.trials {
		v := viewBtCard(card, cards, sinksOut, ins)
		if !v.present {
			if links, err := liveBluez.links(); err == nil {
				for _, l := range links {
					if l.addr == t.key {
						v.linked, v.channel = l.connected, l.music
					}
				}
			}
		}
		if t.adapter >= 0 {
			v.tx, v.txOK = adapterSent(t.adapter)
		}
		switch t.see(v, now) {
		case trialPassed:
			endTrial(card)
			if btc.judged == nil {
				btc.judged = map[string]string{}
			}
			btc.judged[card] = t.level
			if t.proven {
				continue
			}
			passLevel(t.key, t.level)
			log.Printf("bluetooth music: %s plays well at %s (%d kbit/s sent)", card, t.level, t.kbps)
		case trialFailed:
			levelFailed(card, t.key, t.name, t.level, fmt.Sprintf("%s (sound for %d s, last rate %d kbit/s)", t.why, int(t.flowed.Seconds()), t.lastKbps))
			go checkBtCodec()
		case trialEnded:
			endTrial(card)
			setTrial(t.key, "")
		default:
			plays = plays || v.player || !v.present
		}
	}
	trialPlays.Store(plays)
}

// watchTrials looks after every change, and regularly while a player plays.
func watchTrials() {
	for range time.Tick(trialLook) {
		if trialActive.Load() && (trialWake.Swap(false) || trialPlays.Load()) {
			checkBtTrials()
		}
	}
}

// stopTrials runs when the service is stopped: trials that look fine so
// far must not count as failed at the next start.
func stopTrials() {
	if !btc.TryLock() {
		return // in the middle of a switch
	}
	defer btc.Unlock()
	for _, t := range btc.trials {
		if !t.suspect(time.Now()) {
			setTrial(t.key, "")
		}
	}
}

// waitCodec waits until the card plays music at the level: switch-codec
// answers before the device has agreed.
func waitCodec(card, level string, timeout time.Duration) bool {
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		for _, c := range a2dpCards() {
			if c.name == card && cardCodec(card) == level {
				return true
			}
		}
	}
	return false
}
