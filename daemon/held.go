package main

// Music that a Bluetooth switch stopped goes on by itself.
//
// A switch of the quality keeps the music playing (btpark.go). Only when the
// device's output does not come back in time, or the device hangs and has to
// be connected again, the players are paused. They are the ones held here:
// what played right before, and was paused by this service because of its own
// switch. Once music goes to the same device again they are started again.
//
// Nothing else is ever started. It is over when the user plays or stops
// something, when the device goes away for another reason than hanging, when
// music goes elsewhere, and after a while. So nothing starts on the phone's
// speaker, and nothing the user paused.

import (
	"context"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	heldFor   = 2 * time.Minute // a hanging device needs one until it is back
	heldReady = 2 * time.Second // the output is there so long
)

type heldMusic struct {
	addr    string
	players []string
	at      time.Time
	from    time.Time   // when the switch began
	over    *time.Timer // when it took too long
	ready   time.Time   // since when music goes to the device again
	stop    func()      // of the look at what the user does
	again   *time.Timer // the next look
}

// heldView is what one look says.
type heldView struct {
	drop    btDrop    // the last end of the device's connection
	ours    time.Time // when the service last disconnected it
	call    bool
	here    bool // music goes to the device, and no player waits elsewhere
	playing bool // something plays already
}

type heldAct int

const (
	heldWait heldAct = iota
	heldPlay
	heldDrop
)

// next decides; it is asked after every change and heldReady after one that
// was good.
func (h *heldMusic) next(v heldView, now time.Time) (heldAct, string) {
	switch {
	case now.Sub(h.at) > heldFor:
		return heldDrop, "it took too long"
	case v.playing:
		return heldDrop, "something plays already"
	case v.drop.at.After(h.from) && v.drop.reason != dropTimeout && (v.ours.IsZero() || v.drop.at.Before(v.ours) || v.drop.at.After(v.ours.Add(recoverHang))):
		return heldDrop, "the device was disconnected"
	case v.call || !v.here:
		h.ready = time.Time{}
		return heldWait, ""
	case h.ready.IsZero():
		h.ready = now
		return heldWait, ""
	case now.Sub(h.ready) < heldReady:
		return heldWait, ""
	}
	return heldPlay, ""
}

// ---------- live ----------

var (
	held struct {
		sync.Mutex
		m *heldMusic
	}
	lastSwitch struct { // of the quality or the profile, by this service
		sync.Mutex
		addr string
		at   time.Time
	}
)

func noteSwitch(card string) {
	lastSwitch.Lock()
	defer lastSwitch.Unlock()
	lastSwitch.addr, lastSwitch.at = cardAddr(card), time.Now()
}

// switchedAway: the device whose music is gone because of a switch of ours,
// "": none.
func switchedAway(now time.Time) string {
	lastSwitch.Lock()
	addr, at := lastSwitch.addr, lastSwitch.at
	lastSwitch.Unlock()
	if addr != "" && (now.Sub(at) < trialSoon || now.Sub(at) < heldFor && recovering(addr)) {
		return addr
	}
	return ""
}

// holdMusic: these players were just paused because of a switch of the
// device.
func holdMusic(addr string, players []string) {
	if addr == "" || len(players) == 0 {
		return
	}
	held.Lock()
	defer held.Unlock()
	if held.m != nil {
		if held.m.addr == addr {
			for _, p := range players {
				held.m.players = with(held.m.players, p)
			}
			return
		}
		endHeld("")
	}
	h := &heldMusic{addr: addr, players: slices.Clone(players), at: time.Now(), from: time.Now()}
	lastSwitch.Lock()
	if lastSwitch.addr == addr && !lastSwitch.at.IsZero() {
		h.from = lastSwitch.at // the device may have gone right after it
	}
	lastSwitch.Unlock()
	stop, ok := watchPlayers(func() { userPlayed(h) })
	if !ok {
		return // what the user does would not be seen
	}
	h.stop = stop
	h.over = time.AfterFunc(heldFor+time.Second, resumeHeld)
	held.m = h
}

// userPlayed: the user started or stopped a player.
func userPlayed(h *heldMusic) {
	held.Lock()
	defer held.Unlock()
	if held.m == h {
		endHeld("the user took over")
	}
}

// endHeld: held is locked.
func endHeld(why string) {
	h := held.m
	if held.m = nil; h == nil {
		return
	}
	if h.stop != nil {
		h.stop()
	}
	for _, t := range []*time.Timer{h.again, h.over} {
		if t != nil {
			t.Stop()
		}
	}
	if why != "" {
		log.Printf("bluetooth switch: the paused music stays paused: %s", why)
	}
}

// resumeHeld looks whether the music can go on; after every change of the
// streams and outputs.
func resumeHeld() {
	held.Lock()
	h := held.m
	held.Unlock()
	if h == nil {
		return
	}
	v := viewHeld(h.addr) // unlocked: a switch that holds the routing may want to note players
	held.Lock()
	defer held.Unlock()
	if held.m != h {
		return
	}
	was := h.ready
	act, why := h.next(v, time.Now())
	switch act {
	case heldDrop:
		endHeld(why)
	case heldWait:
		if !h.ready.IsZero() && was.IsZero() {
			h.again = time.AfterFunc(heldReady+100*time.Millisecond, resumeHeld)
		}
	case heldPlay:
		players := h.players
		endHeld("") // first: its own signals must not count as the user's
		for _, p := range players {
			// a player that hangs takes a while: is the device still there?
			if mprisStatus(p) != "Paused" || !liveBluez.lastDrop(h.addr).at.Equal(v.drop.at) || !viewHere(h.addr) {
				continue
			}
			log.Printf("bluetooth switch: the music goes on")
			if err := mprisCall(p, "Play"); err != nil {
				log.Printf("bluetooth switch: play %s: %v", p, err)
			}
		}
	}
}

func viewHeld(addr string) heldView {
	v := heldView{drop: liveBluez.lastDrop(addr), ours: recoverDropped(addr), call: inCall()}
	if v.call {
		return v
	}
	v.here = viewHere(addr)
	v.playing = v.here && len(mprisPlaying()) > 0
	return v
}

func viewHere(addr string) bool {
	mu.Lock()
	active := outs.active
	mu.Unlock()
	if active != addr { // or another Bluetooth device has the music
		return false
	}
	sk, ins, ok := soundState()
	mods, err := looks.list("modules")
	return ok && err == nil && heldHere(addr, sk, ins, routeTarget(mods))
}

// heldHere: the device has its output, the policy sends music there, and no
// player is left on another one.
func heldHere(addr string, sk []sinkInfo, ins []input, target string) bool {
	bt, ok := btSinkOf(sk, cardOf(addr))
	if !ok || !strings.HasPrefix(target, "bta2dp") || callRoute(target) {
		return false
	}
	on := map[string]bool{bt.idx: true}
	for _, s := range sk {
		if s.master == bt.name {
			on[s.idx] = true
		}
	}
	for _, in := range ins {
		if !on[in.sink] && !isEqStream(in) && eqGroups[in.props["policy.group"]] {
			return false
		}
	}
	return true
}

func mprisStatus(name string) string {
	if busConn == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var v dbus.Variant
	if err := busConn.Object(name, "/org/mpris/MediaPlayer2").CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0,
		"org.mpris.MediaPlayer2.Player", "PlaybackStatus").Store(&v); err != nil {
		return ""
	}
	return variantString(v)
}

// tookOver: a player says that it was started or stopped.
func tookOver(sig *dbus.Signal) bool {
	if sig == nil || sig.Name != "org.freedesktop.DBus.Properties.PropertiesChanged" || len(sig.Body) < 2 {
		return false
	}
	m, ok := sig.Body[1].(map[string]dbus.Variant)
	s := variantString(m["PlaybackStatus"])
	return ok && (s == "Playing" || s == "Stopped")
}

// watchPlayers calls f when one is started or stopped; only while music is
// held, on a connection of its own.
var watchPlayers = func(f func()) (stop func(), ok bool) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, false
	}
	ch := make(chan *dbus.Signal, 16)
	conn.Signal(ch)
	if err := conn.AddMatchSignal(dbus.WithMatchObjectPath("/org/mpris/MediaPlayer2"), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
		dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, "org.mpris.MediaPlayer2.Player")); err != nil {
		conn.Close()
		return nil, false
	}
	go func() {
		for sig := range ch {
			if tookOver(sig) {
				f()
			}
		}
	}()
	return func() { go conn.Close() }, true
}
