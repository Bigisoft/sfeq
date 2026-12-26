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
//   - passes after two things: trialSound of a player playing while the
//     Bluetooth adapter really sends about as much as the level needs (a
//     device may report a ready transport and then take no data; where the
//     adapter's counter cannot be read, trialBlind of playing), and then a
//     pause the device answers. An idle stream is suspended, and a device
//     that hangs does not answer that: BlueZ calls the transport idle all
//     the same, but removes it some seconds later. So it must stay for
//     trialIdle, or music must flow again;
//   - fails when a player waits trialStall for the transport or for the
//     data to flow, when the device goes away while a player wants to
//     play, or within trialSoon after our switch;
//   - also fails when the device stays connected but loses its music mode;
//   - ends undecided when the device goes away without having been used, or
//     while the sound was flowing, when the phone ended the connection (the
//     user did), or when another output takes over.
//
// A level that passed is still watched once per connection, because what
// worked with both earbuds may not work with one; then only silence counts
// as a failure, after trialStallProven.
//
// A failed level is kept in the device's record (Failed) until the user
// chooses that very level for the device again: the device goes back to the
// best level that passed on it, or Standard, never to one that is untried,
// because every failure costs the user a silent, maybe hanging device. The running trial is in the record
// too (Trial), so one that the service did not survive counts as failed.

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// Sound this long, then a pause: the level works. Of the failures seen
	// most came with the first pause, at the latest 144 s after the start,
	// and the only one in the middle of the music after 40 s: three times
	// that. Longer would hardly ever end, as pauses count for nothing.
	trialSound = 2 * time.Minute
	trialBlind = 3 * time.Minute // the same without the adapter's counter
	trialStall = 5 * time.Second // a player waits this long: it does not
	// the same for a level that worked before
	trialStallProven = 15 * time.Second

	trialSoon = 30 * time.Second // a drop this soon after our switch is its doing
	trialGap  = 10 * time.Second // looks further apart do not count as sound
	trialLook = 2 * time.Second  // how often to look while a player plays

	// longer than BlueZ waits for an answer (10 s, then 2 s to abort)
	trialIdle = 20 * time.Second
	trialRest = 40 * time.Second // how long to look for that after a pause began

	btQuick   = 2 * time.Second  // before the first regular look at a card
	btHoldMax = 10 * time.Second // the longest the equalizer waits for a level to be left
)

// trialView is what one look at the sound service says about a device.
type trialView struct {
	present bool // its card is there and not off
	call    bool // it is in its call profile
	player  bool // a player that is not paused plays to it
	running bool // its sink runs, so its transport has started
	linked  bool // without music mode only: BlueZ still has the device connected
	channel bool // and its music channel still exists
	idle    bool // BlueZ calls its transport idle
	byPhone bool // the phone ended the connection
	lost    bool // the connection ended because the device did not answer
	txOK    bool // the adapter's counter was read
	tx      int64
}

// levelKbps is the bitrate of the levels that need a trial.
var levelKbps = map[string]int64{"sbc_xq_552": 552, "sbc_xq_453": 453}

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
	switched         bool      // began with our switch
	proven           bool      // the level passed a trial before
	flows            bool      // at the last look the data went out as it should
	sounded          bool      // it played long enough; only the pause is missing
	hung             bool      // the sound service gave no answer since the last look
	idle             time.Time // since when its transport is idle after that
	rest             time.Time // since when no player plays
	adapter          int       // the number of its Bluetooth adapter, -1 unknown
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
	hung := t.hung
	t.hung = false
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
		if !v.byPhone && !t.proven && !t.sounded && (soon || before.player && !flowed) {
			t.why = "the device dropped the connection or its music mode"
			return trialFailed
		}
		// a device that does not answer a pause may block the sound service
		// before anybody sees the pause
		paused := !t.rest.IsZero() && now.Sub(t.rest) < trialRest
		if v.lost && !t.proven && t.flowed > 0 && (paused || hung) {
			t.why = "the device did not answer any more"
			return trialFailed
		}
		return trialEnded
	}
	if !v.player {
		t.stall = time.Time{}
		if t.rest.IsZero() {
			t.rest = now
		}
		if t.sounded && v.idle {
			if t.idle.IsZero() {
				t.idle = now
			}
			if now.Sub(t.idle) >= trialIdle {
				return trialPassed
			}
		}
		return trialOpen
	}
	t.rest = time.Time{}
	if !v.running {
		t.why = "the transport did not start"
		return t.stalled(now, now)
	}
	if !before.player || !before.running || gap <= 0 {
		t.stall = time.Time{}
		return trialOpen // playing began: judge from the next look on
	}
	if gap > trialGap {
		// nobody looked (the phone may have slept): nothing to judge
		t.stall, t.flows = time.Time{}, flowed
		return trialOpen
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
	t.flowed += gap
	if t.flowed < need {
		return trialOpen
	}
	t.sounded = true
	if t.proven || t.flows && !t.idle.IsZero() {
		return trialPassed
	}
	return trialOpen
}

// watch: look again soon, not only when something changes.
func (t *btTrial) watch(v trialView, now time.Time) bool {
	switch {
	case !v.present:
		return true
	case v.call:
		return false
	case v.player:
		return !t.sounded || !t.idle.IsZero() || !t.stall.IsZero()
	}
	return t.sounded && now.Sub(t.rest) < trialRest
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
		d.Excused = ""
	})
}

// worksElse: the level worked on the device before, so a failure may have
// another cause. Not twice in a row: then it may be the level after all, and
// every failure costs the user a silent device. An untried level can freeze
// a device so that Standard does not start either; that is its fault.
func worksElse(rec btDevice, level string) bool {
	return slices.Contains(rec.Proven, level) && rec.Excused != level
}

// excuseLevel takes a failure back.
func excuseLevel(key, level string, chosen bool) {
	saveBtDevice(key, func(d *btDevice) {
		d.Failed, d.Proven, d.Excused = without(d.Failed, level), with(d.Proven, level), level
		if chosen && d.Codec == "" {
			d.Codec = level
		}
	})
}

// failLevel records a failure and says whether it is a new one. The best
// level that passed before, else Standard, is used from now on (restLevel),
// and BlueZ must forget the one that failed.
func failLevel(key, level string) bool {
	isNew := !slices.Contains(btDeviceRecord(key).Failed, level)
	saveBtDevice(key, func(d *btDevice) {
		d.Trial, d.Proven, d.Failed = "", without(d.Proven, level), with(d.Failed, level)
		d.Forget = true
		if d.Codec == level {
			d.Codec = "" // the choice did not work
		}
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
		log.Printf("bluetooth music: the trial of %s was cut short, that level is not used again by itself", level)
		failLevel(k, level)
	}
}

// ---------- leaving a level at once ----------

// btHold: since when the equalizer waits for a Bluetooth device to leave a
// level. Its own stream would start the transport at that level.
type btHold map[string]time.Time

func (h btHold) wait(sink string, leaving bool, now time.Time) bool {
	if !leaving {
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
	trialAfter  atomic.Bool // and once more after that
	trialActive atomic.Bool // a trial is open
	trialPlays  atomic.Bool // with a player playing: look regularly

	sentBy = adapterSent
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
	was := btDeviceRecord(key)
	isNew := failLevel(key, level)
	startRecover(key, name) // it may hang now, or have lost its music channel
	back := restLevel(btDeviceRecord(key))
	if back != "sbc" && btc.autoRuns[key].at.IsZero() {
		delete(btc.auto, card) // one switch to it, if the device is not there yet
	}
	log.Printf("bluetooth music: %s failed at %s: %s; back to %s", card, level, why, back)
	rememberRecord(key, was)
	other := worksElse(was, level)
	if (other || soundCalls.calls() >= soundStuckFrom) &&
		addDoubt(key, doubt{level: level, back: back, chosen: was.Codec == level, isNew: isNew, own: !other}) {
		return // the user is told when it is clear what failed
	}
	if isNew {
		go func() {
			if err := notifyFailed(name, back); err != nil {
				log.Printf("bluetooth music: notification: %v", err)
			}
		}()
	}
}

// flowingTrials takes that look without asking for the outputs and streams,
// which makes gaps in the music: while the adapter sends, be it too little over
// a weak link, what played at the last look plays on. After a longer time
// without a look it is only noted what was sent, and judged at the next one.
// After an event (woke) there always is a next one: an output sends on for some
// seconds in a pause, so the look at the event itself does not show the pause.
// False: it has to be asked.
func flowingTrials(woke bool) bool {
	cardsOut, err := looks.list("cards")
	if err != nil {
		return false
	}
	cards, now, plays, again := parseCards(cardsOut), time.Now(), false, woke
	views := map[*btTrial]trialView{}
	for card, t := range btc.trials {
		here := viewBtCard(card, cards, "", nil)
		if !here.present || here.call || t.adapter < 0 {
			return false
		}
		tx, ok := sentBy(t.adapter)
		v, flows := t.flowing(tx, now)
		if !ok || !flows {
			return false
		}
		views[t] = v
		again = again || now.Sub(t.last) > trialGap
	}
	for card, t := range btc.trials {
		if t.see(views[t], now) == trialPassed {
			trialJudged(card, t)
			continue
		}
		plays = plays || t.watch(views[t], now)
	}
	trialPlays.Store(plays)
	if again {
		trialAfter.Store(true)
	}
	return true
}

// flowing: the last look, with the adapter's counter of now.
func (t *btTrial) flowing(tx int64, now time.Time) (trialView, bool) {
	v := t.before
	gap := now.Sub(t.last)
	if !v.present || v.call || !v.player || !v.running || !v.txOK || gap <= 0 || tx <= v.tx ||
		gap <= trialGap && (tx-v.tx)*8/max(gap.Milliseconds(), 1) < levelKbps[t.level]/5 {
		return v, false
	}
	v.tx = tx
	return v, true
}

// trialJudged: the level passed in this connection; btc is locked.
func trialJudged(card string, t *btTrial) {
	endTrial(card)
	if btc.judged == nil {
		btc.judged = map[string]string{}
	}
	btc.judged[card] = t.level
	if t.proven {
		if btDeviceRecord(t.key).Excused == t.level {
			saveBtDevice(t.key, func(d *btDevice) { d.Excused = "" })
		}
		return
	}
	passLevel(t.key, t.level)
	go checkBtCodec() // for the app
	log.Printf("bluetooth music: %s plays well at %s (%d kbit/s sent) and answered a pause", card, t.level, t.lastKbps)
}

// checkBtTrials takes a look at the devices on trial.
func checkBtTrials(woke bool) {
	btc.Lock()
	defer btc.Unlock()
	if len(btc.trials) == 0 {
		return
	}
	if flowingTrials(woke) {
		return
	}
	var out [3]string
	for i, what := range []string{"cards", "sinks", "sink-inputs"} {
		var err error
		if out[i], err = pactl("list", what); errors.Is(err, errNoRouteOutput) {
			trialWake.Store(true) // nothing hangs, but no music plays there
		} else if err != nil {
			// the sound service is busy or gone: no verdict, look again
			for _, t := range btc.trials {
				t.hung = true
			}
			trialWake.Store(true)
			return
		}
	}
	cardsOut, sinksOut, insOut := out[0], out[1], out[2]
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
			// after that look: what it saw gone has its reason by now
			why := liveBluez.dropped(t.key, t.last)
			v.byPhone, v.lost = why == dropLocal, why == dropTimeout
		}
		if t.sounded && v.present && !v.player {
			info, err := liveBluez.lookup(t.key)
			v.idle = err == nil && info.transport == "idle"
		}
		if t.adapter >= 0 {
			v.tx, v.txOK = sentBy(t.adapter)
		}
		switch t.see(v, now) {
		case trialPassed:
			trialJudged(card, t)
		case trialFailed:
			levelFailed(card, t.key, t.name, t.level, fmt.Sprintf("%s (sound for %d s, last rate %d kbit/s)", t.why, int(t.flowed.Seconds()), t.lastKbps))
			go checkBtCodec()
		case trialEnded:
			endTrial(card)
			setTrial(t.key, "")
		default:
			plays = plays || t.watch(v, now)
		}
	}
	trialPlays.Store(plays)
}

// lookAtTrials looks after every change, and regularly while a player plays.
func lookAtTrials() {
	if !trialActive.Load() {
		return
	}
	woke, after := trialWake.Swap(false), trialAfter.Swap(false)
	if woke || after || trialPlays.Load() {
		checkBtTrials(woke)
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
