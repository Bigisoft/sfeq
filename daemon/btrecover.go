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
//     the case, then to pair again; the service never removes a pairing.

import (
	"context"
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
	high               bool // in the mode of the levels above Standard
	kbps               int  // the bitrate it is set to, 0 unknown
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
	recoverDone       recoverAct = "done"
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
	cardOff                   bool // the music channel is there, but nothing uses it
	call                      bool
	forgetting                bool // BlueZ is still to forget the failed level
}

type btRecover struct {
	name   string
	stage  int       // 0 begun, 1 channel, 2 disconnected, 3 and 4 connected
	since  time.Time // of the stage
	ours   bool      // we disconnected it and it has not been back since
	good   time.Time // since when all is well, zero: it is not
	cardOn bool      // switching the card on was tried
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
		r.since, r.good = now, time.Time{}
		return recoverWait
	}
	if v.connected && r.stage >= 3 {
		r.ours = false
	}
	if v.connected && v.music && !v.high {
		if r.good.IsZero() {
			r.good = now
		}
		held := now.Sub(r.good)
		if v.cardOff && !r.cardOn && held >= recoverFirst {
			r.cardOn, r.good = true, now
			return recoverCard
		}
		if held >= recoverHolds {
			return recoverDone
		}
		return recoverWait
	}
	r.good = time.Time{}
	step := func(a recoverAct) recoverAct { r.stage++; r.since = now; return a }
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

// noMusic: since when a connected device has no music channel, by address.
type noMusic map[string]time.Time

// look returns the addresses of the devices that have been without one for
// a while (it may take some seconds after connecting).
func (n noMusic) look(links []btLink, now time.Time) []string {
	var res []string
	for _, l := range links {
		if !l.connected || l.music {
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
	return conn.Object("org.bluez", dev).CallWithContext(ctx, "org.bluez.Device1."+method, 0, args...).Err
}

var recovery struct {
	sync.Mutex
	run     map[string]*btRecover // by address
	cooled  map[string]time.Time  // no new try before that
	quiet   noMusic
	dropped map[string]time.Time // when the service disconnected a device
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

// stopRecover: the user chose a level for the device.
func stopRecover(addr string) {
	recovery.Lock()
	defer recovery.Unlock()
	delete(recovery.run, addr)
	delete(recovery.cooled, addr)
}

func watchRecover() {
	n := 0
	for range time.Tick(recoverLook) {
		recovery.Lock()
		running := len(recovery.run) > 0
		recovery.Unlock()
		if n++; running || n%5 == 0 || time.Now().UnixNano() < forgetSoon.Load() {
			checkForget()
		}
		if running {
			checkRecover()
		}
	}
}

func checkRecover() {
	links, err := liveBluez.links()
	if err != nil {
		return
	}
	cardsOut, err := pactl("list", "cards")
	if err != nil {
		return // hangs with the device: look again
	}
	sinksOut, err := pactl("list", "sinks")
	if err != nil {
		return
	}
	cards, call := parseCards(cardsOut), callRunning(inputs())
	type todo struct {
		addr, card string
		link       btLink
		act        recoverAct
	}
	var acts []todo
	recovery.Lock()
	for addr, r := range recovery.run {
		t := todo{addr: addr, card: "bluez_card." + strings.ReplaceAll(addr, ":", "_")}
		v := recoverView{call: call, forgetting: forgetPending(addr)}
		for _, l := range links {
			if l.addr == addr {
				t.link = l
				v.known, v.powered, v.connected, v.music, v.high = true, l.powered, l.connected, l.music, l.mustLeave(btDeviceRecord(addr))
			}
		}
		for _, c := range cards {
			// off while another Bluetooth output is in use is the policy's choice
			if c.name == t.card && c.active == "off" && slices.Contains(c.profiles, "a2dp_sink") && !strings.Contains(sinksOut, "Name: bluez_sink.") {
				v.cardOff = true
			}
		}
		if t.act = r.next(v, time.Now()); t.act == recoverWait {
			continue
		}
		switch t.act {
		case recoverDone, recoverStop, recoverGiveUp:
			delete(recovery.run, addr)
		}
		if d := btDeviceRecord(addr); t.act == recoverDone && len(d.Failed) > 0 && restLevel(d) != "sbc" {
			// back at Standard after a failure: once to the best level that works
			wantLevel(addr, restLevel(d), time.Now())
			go checkBtCodec()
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
			err = liveBluez.call(t.link.path, "ConnectProfile", a2dpSinkUUID)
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
			err = liveBluez.call(t.link.path, "Connect")
		case recoverCard:
			_, err = pactl("set-card-profile", t.card, "a2dp_sink")
		default:
			err = nil
		}
		if err != nil {
			log.Printf("bluetooth music: %s: %s: %v", t.card, t.act, err)
		}
	}
}

// btSilent is what State says about a device that is connected without a
// music channel.
type btSilent struct {
	Name    string `json:"name"`
	Working bool   `json:"working"` // the service is getting it back
}

func silentDevices() []btSilent {
	links, err := liveBluez.links()
	if err != nil {
		return nil
	}
	recovery.Lock()
	defer recovery.Unlock()
	if recovery.quiet == nil {
		recovery.quiet = noMusic{}
	}
	var res []btSilent
	for _, a := range recovery.quiet.look(links, time.Now()) {
		for _, l := range links {
			if l.addr == a {
				res = append(res, btSilent{l.name, recovery.run[a] != nil})
			}
		}
	}
	return res
}
