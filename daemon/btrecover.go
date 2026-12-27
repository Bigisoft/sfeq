package main

// Getting the music back after a higher level failed.
//
// BlueZ remembers the endpoint of the last stream that was opened and opens
// it again whenever the phone connects the device, also when the device
// hung on it. So a device that failed at a level comes back at that very
// level, hangs again, and only pairing it again ends that. BlueZ offers no
// call to forget the endpoint; opening another one replaces it, and a small
// helper can take it out of BlueZ's file (btforget.go). Hence:
//   - quickFix: a device that comes back at a level it failed at is
//     switched the moment its card appears, while it may still answer;
//   - btRecover: a device that is connected without working music after such
//     a failure gets its music channel connected again, then one full
//     disconnect and connect. In between BlueZ is made to forget the level,
//     so that the device comes back at Standard.
//     It is bounded, waits for calls, and stops as soon as the user (or the
//     device) disconnects. If it does not help, the user is told to use
//     the case, then to restart the sound (restartsound.go), then to pair
//     again; the service never removes a pairing.

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// ---------- a device that comes back at a level it failed at ----------

const (
	fixFor  = 3 * time.Second // from the card's appearance
	fixLook = 150 * time.Millisecond
)

type fixOps struct {
	codec    func() string
	switchTo func(level string) error
	now      func() time.Time
	sleep    func(time.Duration)
}

// quickFix switches a card away from a level it must not play. leave says
// where to, "" for nowhere. needed: it had to be switched; ok: it was.
func quickFix(o fixOps, leave func(have string) string) (needed, ok bool) {
	for end := o.now().Add(fixFor); o.now().Before(end); o.sleep(fixLook) {
		have := o.codec()
		if have == "" {
			continue // the card is not ready yet
		}
		to := leave(have)
		if to == "" {
			return needed, needed // a switch that reported an error came through
		}
		needed = true
		if o.switchTo(to) == nil {
			return true, true
		}
	}
	return needed, false
}

// ---------- BlueZ's view of the devices that play music ----------

type btLink struct {
	path               dbus.ObjectPath
	addr, name         string
	adapter            string // the address of the phone's adapter
	powered, connected bool
	music              bool // its music channel (a transport) exists
	pending            bool // and is just being started
	high               bool // in the mode of the levels above Standard
	kbps               int  // the bitrate it is set to, 0 unknown
	noOut              bool // the sound service has no output for it (btgone.go)
}

func variantBool(v dbus.Variant) bool { b, _ := v.Value().(bool); return b }

func btLinks(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant) []btLink {
	var res []btLink
	for p, ifs := range objs {
		d, ok := ifs["org.bluez.Device1"]
		if !ok {
			continue
		}
		uuids, _ := d["UUIDs"].Value().([]string)
		if !slices.ContainsFunc(uuids, func(u string) bool { return strings.EqualFold(u, a2dpSinkUUID) }) {
			continue
		}
		l := btLink{path: p, addr: strings.ToUpper(variantString(d["Address"])), name: variantString(d["Alias"]),
			connected: variantBool(d["Connected"])}
		if a, ok := d["Adapter"].Value().(dbus.ObjectPath); ok {
			l.powered = variantBool(objs[a]["org.bluez.Adapter1"]["Powered"])
			l.adapter = strings.ToUpper(variantString(objs[a]["org.bluez.Adapter1"]["Address"]))
		}
		for tp, tifs := range objs {
			t, ok := tifs["org.bluez.MediaTransport1"]
			if !ok || !strings.HasPrefix(string(tp), string(p)+"/") {
				continue
			}
			l.music = true
			l.pending = l.pending || variantString(t["State"]) == "pending"
			if c, ok := t["Codec"].Value().(byte); ok && c == 0 {
				s, ok := parseSBC(variantBytes(t["Configuration"]))
				if ok {
					l.high, l.kbps = l.high || s.dual(), s.kbps()
				}
			}
		}
		res = append(res, l)
	}
	return res
}

// ---------- the steps back to music ----------

// mustLeave: it is still at a level that failed, or above the Standard the
// user chose. Its bitrate tells the level; a device may limit that.
func (l btLink) mustLeave(rec btDevice) bool {
	if !l.high {
		return false
	}
	level := btCodecs[0]
	for _, x := range btCodecs {
		if int64(l.kbps) <= levelKbps[x] {
			level = x
		}
	}
	return rec.Codec == "sbc" || slices.Contains(rec.Failed, level)
}

type recoverAct string

const (
	recoverWait       recoverAct = ""
	recoverProfile    recoverAct = "connect its music channel"
	recoverDisconnect recoverAct = "disconnect it"
	recoverConnect    recoverAct = "connect it again"
	recoverCard       recoverAct = "switch its card to music"
	recoverDone       recoverAct = "ready" // whether it plays shows when something does
	recoverStop       recoverAct = "stop"
	recoverGiveUp     recoverAct = "give up"
)

const (
	recoverFirst   = 5 * time.Second  // for the phone and the device themselves
	recoverHang    = 15 * time.Second // for a correction, and after each step
	recoverPause   = 4 * time.Second  // between disconnecting and connecting
	recoverForget  = 20 * time.Second // the longest to wait there for BlueZ to forget
	recoverHolds   = 10 * time.Second // music this long: it is back
	recoverCooling = 5 * time.Minute  // after giving up, before another try
	recoverLook    = 2 * time.Second
)

type recoverView struct {
	known, powered, connected bool
	music, high               bool
	cardOff                   bool // the music channel is there, but the sound service has no output for it
	elsewhere                 bool // the same, because the music plays elsewhere by choice
	waits                     bool // a player plays to it, but the transport does not start
	standard                  bool // the music channel is there, at Standard
	call                      bool
	forgetting                bool // BlueZ is still to forget the failed level
}

type btRecover struct {
	name   string
	stage  int       // 0 begun, 1 channel, 2 disconnected, 3 and 4 connected
	since  time.Time // of the stage
	ours   bool      // we disconnected it and it has not been back since
	good   time.Time // since when all is well, zero: it is not
	off    time.Time // since when only the output is missing, zero: it is not
	cardOn bool      // switching the card on was tried in this connection
	std    bool      // Standard did not start either

	trying  bool // connectDevice is at work
	waiting bool // and is refused at once
}

// tried: connectDevice has ended.
func (r *btRecover) tried(end connectEnd, now time.Time) {
	r.trying, r.waiting, r.since = false, false, now
	switch {
	case end == connectLater:
		r.stage-- // once more after the call
	case end == connectBusy:
		r.stage = 4 // give up: no second round, and no disconnect if it is connected
	}
}

func newRecover(name string, now time.Time) *btRecover { return &btRecover{name: name, since: now} }

func (r *btRecover) next(v recoverView, now time.Time) recoverAct {
	if !v.known || !v.powered {
		return recoverStop
	}
	if !v.connected && !r.ours {
		return recoverStop // the user or the device ended it
	}
	if v.call {
		r.since, r.good, r.off = now, time.Time{}, time.Time{}
		return recoverWait
	}
	if v.connected && r.stage >= 3 {
		r.ours = false
	}
	step := func(a recoverAct) recoverAct {
		r.stage++
		r.since = now
		if a == recoverDisconnect {
			r.cardOn, r.off = false, time.Time{}
		}
		return a
	}
	if v.connected && v.music && !v.high && (v.cardOff || v.waits) {
		// not back: no sound can go to it
		r.good = time.Time{}
		if r.off.IsZero() {
			r.off = now
		}
		held := now.Sub(r.off)
		switch {
		case !r.cardOn && held >= recoverFirst:
			r.cardOn, r.off = true, now
			return recoverCard
		case !r.cardOn || held < recoverHolds:
			return recoverWait
		}
		r.std = r.std || v.standard
		if r.stage < 2 { // one full reconnect
			r.stage, r.ours = 1, true
			return step(recoverDisconnect)
		}
		return recoverGiveUp
	}
	r.off = time.Time{}
	if v.connected && v.music && !v.high {
		if r.good.IsZero() {
			r.good = now
		}
		switch {
		case now.Sub(r.good) < recoverHolds:
			return recoverWait
		case v.elsewhere:
			return recoverStop
		}
		return recoverDone
	}
	r.good = time.Time{}
	if r.trying {
		return recoverWait
	}
	age := now.Sub(r.since)
	switch r.stage {
	case 0:
		if !v.music && age >= recoverFirst {
			return step(recoverProfile)
		}
		if v.music && age >= recoverHang {
			r.stage, r.ours = 1, true // the channel is there but hangs
			return step(recoverDisconnect)
		}
	case 1:
		if age >= recoverHang {
			r.ours = true
			return step(recoverDisconnect)
		}
	case 2:
		if age >= recoverPause && (!v.forgetting || age >= recoverForget) {
			return step(recoverConnect)
		}
	case 3:
		if age >= recoverHang {
			if v.connected {
				return recoverGiveUp
			}
			return step(recoverConnect)
		}
	default:
		if age >= recoverHang {
			return recoverGiveUp
		}
	}
	return recoverWait
}

// ---------- connected, but no music channel ----------

// noMusic: since when a connected device has no music channel, or one the
// sound service cannot use, by address.
type noMusic map[string]time.Time

// refresh forgets what was seen only for a moment when nobody has looked for
// a while: it may have been fine in between.
func (n noMusic) refresh(looked, now time.Time) {
	for a, since := range n {
		if now.Sub(looked) > 3*recoverFirst && looked.Sub(since) < 2*recoverFirst {
			delete(n, a)
		}
	}
}

// look returns the addresses of the devices that have been without one for
// a while (it may take some seconds after connecting).
func (n noMusic) look(links []btLink, now time.Time) []string {
	var res []string
	for _, l := range links {
		if !l.connected || l.music && !l.noOut {
			delete(n, l.addr)
			continue
		}
		since, ok := n[l.addr]
		if !ok {
			n[l.addr], since = now, now
		}
		if now.Sub(since) >= recoverFirst*2 {
			res = append(res, l.addr)
		}
	}
	return res
}

// ---------- live ----------

func (b *systemBluez) links() ([]btLink, error) {
	objs, err := b.objects()
	return btLinks(objs), err
}

// call runs a method of a device and waits for its end.
func (b *systemBluez) call(dev dbus.ObjectPath, method string, args ...interface{}) error {
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		return dbus.ErrClosed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return conn.Object("org.bluez", dev).CallWithContext(ctx, "org.bluez.Device1."+method, dbus.FlagNoAutoStart, args...).Err
}

var recovery struct {
	sync.Mutex
	run     map[string]*btRecover // by address
	cooled  map[string]time.Time  // no new try before that
	quiet   noMusic
	looked  time.Time            // when quiet was last looked at
	silent  []btSilent           // what it said then
	before  map[string]btDevice  // its record before the first failure
	probed  map[string]time.Time // when its card was tried without a recovery
	unheard map[string]time.Time // since when it is seen without an output there
	stuck   map[string]int64     // the run of the sound service that could not reach it
	dropped map[string]time.Time // when the service disconnected a device
	doubts  map[string][]doubt   // failures to judge when the recovery ends
}

// doubt is the failure of a level that worked on the device before. If
// Standard cannot start either, the level is not to blame.
type doubt struct {
	level, back string
	chosen      bool // it was the user's choice
	isNew       bool // the user has not been told
	own         bool // it never worked: its fault, unless the sound service is stuck
}

// rememberRecord keeps what was known of the device before the first failure
// of the running recovery: a stuck sound service proves nothing about it.
func rememberRecord(addr string, was btDevice) {
	recovery.Lock()
	defer recovery.Unlock()
	if _, ok := recovery.before[addr]; ok || recovery.run[addr] == nil {
		return
	}
	if recovery.before == nil {
		recovery.before = map[string]btDevice{}
	}
	recovery.before[addr] = was
}

// addDoubt keeps it until the running recovery ends, false: none runs.
func addDoubt(addr string, d doubt) bool {
	recovery.Lock()
	defer recovery.Unlock()
	if recovery.run[addr] == nil {
		return false
	}
	if recovery.doubts == nil {
		recovery.doubts = map[string][]doubt{}
	}
	recovery.doubts[addr] = append(recovery.doubts[addr], d)
	return true
}

// judgeDoubts ends them and says what to tell the user about, nil: nothing.
// innocent: the device was at Standard and that did not start either.
func judgeDoubts(addr string, l []doubt, innocent bool) (tell *doubt) {
	for i, d := range l {
		if innocent && !d.own {
			log.Printf("bluetooth music: %s: Standard did not start either, so %s is not to blame", cardOf(addr), d.level)
			excuseLevel(addr, d.level, d.chosen)
		} else if d.isNew {
			tell = &l[i]
		}
	}
	return tell
}

// startRecover: a level failed on this device, bring its music back.
func startRecover(addr, name string) {
	recovery.Lock()
	defer recovery.Unlock()
	if !reBtAddr.MatchString(addr) || recovery.run[addr] != nil || time.Now().Before(recovery.cooled[addr]) {
		return
	}
	if recovery.run == nil {
		recovery.run = map[string]*btRecover{}
	}
	recovery.run[addr] = newRecover(name, time.Now())
}

// recoverDropped: when the service last disconnected the device.
func recoverDropped(addr string) time.Time {
	recovery.Lock()
	defer recovery.Unlock()
	return recovery.dropped[addr]
}

// recovering: the music of the device is being brought back.
func recovering(addr string) bool {
	recovery.Lock()
	defer recovery.Unlock()
	return recovery.run[addr] != nil
}

// stopRecover: the user chose a level for the device.
func stopRecover(addr string) {
	recovery.Lock()
	defer recovery.Unlock()
	delete(recovery.run, addr)
	delete(recovery.cooled, addr)
	delete(recovery.doubts, addr)
	delete(recovery.before, addr)
}

var recoverRound int // only of the loop

// lookAtRecovery runs every recoverLook.
func lookAtRecovery() {
	recovery.Lock()
	running := len(recovery.run) > 0
	recovery.Unlock()
	recoverRound++
	if running || recoverRound%5 == 0 || time.Now().UnixNano() < forgetSoon.Load() {
		checkForget()
	}
	if running {
		checkRecover()
	}
	if recoverRound%5 == 0 {
		checkSilent()
	}
}

func checkRecover() {
	links, err := liveBluez.links()
	if err != nil {
		return
	}
	cardsOut, err := looks.list("cards")
	if err != nil {
		return // hangs with the device: look again
	}
	sinksOut, err := looks.list("sinks")
	if err != nil {
		return
	}
	insOut, err := looks.list("sink-inputs")
	if err != nil && !errors.Is(err, errNoRouteOutput) { // then no music plays there
		return
	}
	modsOut, err := looks.list("modules")
	if err != nil {
		return
	}
	cards, ins := parseCards(cardsOut), parseInputs(insOut)
	sk, target, call := parseSinks(sinksOut), routeTarget(modsOut), inCall()
	type todo struct {
		addr, card, name string
		link             btLink
		act              recoverAct
		r                *btRecover
	}
	var acts []todo
	recovery.Lock()
	for addr, r := range recovery.run {
		t := todo{addr: addr, card: cardOf(addr), name: r.name, r: r}
		v := recoverView{call: call, forgetting: forgetPending(addr)}
		for _, l := range links {
			if l.addr == addr {
				t.link = l
				v.standard = l.music && !l.high
				v.known, v.powered, v.connected, v.music, v.high = true, l.powered, l.connected, l.music, l.mustLeave(btDeviceRecord(addr))
			}
		}
		where, play := cardOutput(t.card, cards, sk, target), viewBtCard(t.card, cards, sinksOut, ins)
		if play.player && !play.running { // the state in a kept answer can be old
			looks.stale("sinks")
			if out, err := looks.list("sinks"); err == nil {
				play = viewBtCard(t.card, cards, out, ins)
			} else {
				play.running = true // not known: nothing is done for it now
			}
		}
		v.cardOff, v.elsewhere, v.waits = where == cardNone, where == cardElsewhere, play.player && !play.running
		v.call = v.call || where == cardCall
		if t.act = r.next(v, time.Now()); t.act == recoverWait {
			continue
		}
		switch t.act {
		case recoverDone, recoverStop, recoverGiveUp:
			delete(recovery.run, addr)
			delete(recovery.before, addr)
			if l := recovery.doubts[addr]; len(l) > 0 {
				delete(recovery.doubts, addr)
				go func(name string, innocent bool) {
					if d := judgeDoubts(addr, l, innocent); d != nil {
						if err := notifyFailed(name, d.back); err != nil {
							log.Printf("bluetooth music: notification: %v", err)
						}
					}
				}(r.name, r.std)
			}
			go checkBtCodec() // a switch up may have waited for this
		}
		if t.act == recoverGiveUp {
			if recovery.cooled == nil {
				recovery.cooled = map[string]time.Time{}
			}
			recovery.cooled[addr] = time.Now().Add(recoverCooling)
			go func(name string) {
				if err := notifyNoMusic(name); err != nil {
					log.Printf("bluetooth music: notification: %v", err)
				}
			}(r.name)
		}
		acts = append(acts, t)
	}
	recovery.Unlock()
	for _, t := range acts {
		log.Printf("bluetooth music: getting the music back on %s: %s", t.card, t.act)
		switch t.act {
		case recoverProfile:
			err = nil
			connectDevice(t.r, t.addr, t.act, func() error { return liveBluez.call(t.link.path, "ConnectProfile", a2dpSinkUUID) })
		case recoverDisconnect:
			// it hangs: BlueZ must not open the same format again
			saveBtDevice(t.addr, func(d *btDevice) { d.Forget = true })
			recovery.Lock()
			if recovery.dropped == nil {
				recovery.dropped = map[string]time.Time{}
			}
			recovery.dropped[t.addr] = time.Now()
			recovery.Unlock()
			err = liveBluez.call(t.link.path, "Disconnect")
		case recoverConnect:
			err = nil
			connectDevice(t.r, t.addr, t.act, func() error { return liveBluez.call(t.link.path, "Connect") })
		case recoverCard:
			var took time.Duration
			if took, err = cardOn(pactl, t.card); err != nil {
				checkStuck(t.addr, t.name, took, true)
			}
		default:
			err = nil
		}
		if err != nil {
			log.Printf("bluetooth music: %s: %s: %v", t.card, t.act, err)
		}
	}
}

// cardOn switches a card to music and says how long the last step took. A
// card whose sink went away in a switch that failed still says that it is
// there: only off and on again opens the music channel anew.
func cardOn(pactl func(...string) (string, error), card string) (time.Duration, error) {
	began := time.Now()
	if _, err := pactl("set-card-profile", card, "a2dp_sink"); err != nil {
		return time.Since(began), err
	}
	out, err := pactl("list", "sinks")
	if err != nil {
		return time.Since(began), err
	}
	if _, ok := btSinkOf(parseSinks(out), card); ok {
		return time.Since(began), nil
	}
	if _, err := pactl("set-card-profile", card, "off"); err != nil {
		return time.Since(began), err
	}
	began = time.Now()
	_, err = pactl("set-card-profile", card, "a2dp_sink")
	return time.Since(began), err
}

// checkSilent tries the card of a device that is silent although no level
// failed on it, once per connection, when the sound service may be stuck.
func checkSilent() {
	if soundCalls.calls() < soundStuckFrom {
		return
	}
	links, err := liveBluez.links()
	if err != nil || !markNoOutput(links) {
		return
	}
	for _, l := range toProbe(links, time.Now()) {
		card := cardOf(l.addr)
		log.Printf("bluetooth music: %s has no output, switching it on", card)
		if took, err := cardOn(pactl, card); err != nil {
			log.Printf("bluetooth music: %s: %v", card, err)
			checkStuck(l.addr, l.name, took, false)
		}
	}
}

// toProbe: the devices that have been without an output for a while, and
// that nobody looks after.
func toProbe(links []btLink, now time.Time) []btLink {
	recovery.Lock()
	defer recovery.Unlock()
	if recovery.unheard == nil {
		recovery.unheard, recovery.probed = map[string]time.Time{}, map[string]time.Time{}
	}
	var res []btLink
	for _, l := range links {
		if !l.connected {
			delete(recovery.probed, l.addr)
		}
		if !l.connected || !l.music || !l.noOut || recovery.run[l.addr] != nil {
			delete(recovery.unheard, l.addr)
			continue
		}
		since, ok := recovery.unheard[l.addr]
		if !ok {
			recovery.unheard[l.addr] = now
			continue
		}
		if _, done := recovery.probed[l.addr]; !done && now.Sub(since) >= recoverFirst {
			recovery.probed[l.addr] = now
			res = append(res, l)
		}
	}
	return res
}

// checkStuck: the card of the device could not be switched on. If the sound
// service gets nothing through any more, a recovery ends at once: neither a
// reconnect nor the case helps.
func checkStuck(addr, name string, took time.Duration, inRecovery bool) {
	links, err := liveBluez.links()
	link := err == nil && slices.ContainsFunc(links, func(l btLink) bool { return l.addr == addr && l.connected && l.music })
	run := soundServiceStart()
	if run.IsZero() || !soundStuck(took, link, soundCalls.calls()) {
		return
	}
	told, ok := markStuck(addr, run.UnixNano(), inRecovery, time.Now())
	if !ok {
		return
	}
	log.Printf("bluetooth music: %s: the sound service gets nothing through to BlueZ any more (about %d calls), only a restart of the sound helps", cardOf(addr), soundCalls.calls())
	if !told {
		if err := notifyStuck(name); err != nil {
			log.Printf("bluetooth music: notification: %v", err)
		}
	}
}

// markStuck ends the recovery and takes back what it recorded: no level is to
// blame. told: the user knows already; ok false: the user chose a level
// meanwhile.
func markStuck(addr string, run int64, inRecovery bool, now time.Time) (told, ok bool) {
	recovery.Lock()
	if inRecovery && recovery.run[addr] == nil {
		recovery.Unlock()
		return false, false
	}
	told = recovery.stuck[addr] == run
	if recovery.stuck == nil {
		recovery.stuck = map[string]int64{}
	}
	if recovery.cooled == nil {
		recovery.cooled = map[string]time.Time{}
	}
	recovery.stuck[addr], recovery.cooled[addr] = run, now.Add(recoverCooling)
	was, failed := recovery.before[addr]
	delete(recovery.before, addr)
	delete(recovery.doubts, addr)
	delete(recovery.run, addr)
	recovery.Unlock()
	if failed {
		saveBtDevice(addr, func(d *btDevice) {
			d.Codec, d.Proven, d.Failed, d.Excused = was.Codec, was.Proven, was.Failed, was.Excused
		})
	}
	return told, true
}

// btSilent is what State says about a connected device no sound can go to.
type btSilent struct {
	Addr    string `json:"addr"`
	Name    string `json:"name"`
	Working bool   `json:"working"` // the service is getting it back
	Stuck   bool   `json:"stuck"`   // only a restart of the sound helps
	// it is not connected: the phone is busy with another connection
	Waiting bool `json:"waiting,omitempty"`
}

// withWaiting adds the devices that wait for their connection; recovery is
// locked.
func withWaiting(l []btSilent) []btSilent {
	for a, r := range recovery.run {
		if !r.waiting {
			continue
		}
		s := btSilent{Addr: a, Name: r.name, Working: true, Waiting: true}
		if i := slices.IndexFunc(l, func(x btSilent) bool { return x.Addr == a }); i >= 0 {
			l[i] = s
		} else {
			l = append(l, s)
		}
	}
	return l
}

// silentDevices lists them, and all connected ones by address.
func silentDevices() ([]btSilent, map[string]bool) {
	links, err := liveBluez.links()
	if err != nil {
		return nil, nil
	}
	linked := map[string]bool{}
	for _, l := range links {
		if l.connected {
			linked[l.addr] = true
		}
	}
	known := markNoOutput(links)
	recovery.Lock()
	defer recovery.Unlock()
	if !known { // the sound service is busy: as it was, for those still there
		return withWaiting(slices.DeleteFunc(slices.Clone(recovery.silent), func(s btSilent) bool { return !linked[s.Addr] })), linked
	}
	if recovery.quiet == nil {
		recovery.quiet = noMusic{}
	}
	recovery.quiet.refresh(recovery.looked, time.Now())
	recovery.looked = time.Now()
	run := int64(0)
	if t := soundServiceStart(); !t.IsZero() {
		run = t.UnixNano()
	}
	var res []btSilent
	for _, a := range recovery.quiet.look(links, time.Now()) {
		for _, l := range links {
			if l.addr == a {
				res = append(res, btSilent{Addr: a, Name: l.name, Working: recovery.run[a] != nil, Stuck: run != 0 && recovery.stuck[a] == run})
			}
		}
	}
	recovery.silent = slices.Clone(res)
	return withWaiting(res), linked
}
