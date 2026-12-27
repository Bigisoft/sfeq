package main

// Keeping streams alive while a Bluetooth card is switched (codec or profile).
// A switch makes the card's sink anew: the streams on it lose their sink for a
// moment, the sound service moves them somewhere else or ends them, and the
// equalizer instance on that sink unloads itself. GStreamer players (the media
// player, flowplayer) then stall.
//
// So around a switch:
//  1. the streams on the Bluetooth sink, among them the equalizer instance's
//     own stream (so that instance and the players on it survive), are parked
//     on a silent stand-in sink;
//  2. the switch runs;
//  3. once the card's new sink exists they are moved onto it, the ones that
//     play first. If the sink does not come back in time, the players are
//     paused (MPRIS), as when headphones are pulled out, and the streams go
//     onto the phone's output; if the switch was refused, back onto the old
//     sink.
//
// A switch of the quality (btcodec.go) is only made while nothing plays
// (idle). Only the microphone setting for app calls (appmic.go) switches while
// music plays; about a second of it goes to the stand-in then, unheard.
//
// The routing waits for all this, so it has an end (parkFor, parkEnd), also
// when the sound service hangs. What is left on the stand-in then is taken off it by
// the regular look (clearStandin).
//
// The stand-in stays loaded for the next switch: every sink that comes or
// goes brings the sound service closer to where it finds no Bluetooth device
// any more (soundrun.go), and an unused one sleeps.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	standinSink = "sink.sfeq_standin"
	parkFor     = 8 * time.Second  // the longest to wait for the new sink
	parkEnd     = 11 * time.Second // no question to the sound service goes on after that
	parkLook    = 200 * time.Millisecond
)

type parkOps struct {
	pactl   func(args ...string) (string, error)
	playing func() []string // MPRIS players that play now
	pause   func(name string) error
	sleep   func(time.Duration)
	timeout time.Duration
	phone   func() string // the phone's own output
	// a player had to leave the device's output; nil: nobody wants to know
	displaced func(id, dev string)
	music     bool   // music goes to this device, also what starts meanwhile
	idle      bool   // only when nothing plays
	left      func() // some stream may still be on the stand-in
}

// errPlays: an idle switch was not made, because something plays.
var errPlays = errors.New("music is playing")

// errNotKnown: the same, because the sound service gave no answer.
var errNotKnown = fmt.Errorf("%w, or not: no answer", errPlays)

// btSinkOf: the sink of a Bluetooth card in a sink list.
func btSinkOf(sk []sinkInfo, card string) (sinkInfo, bool) {
	dev := strings.TrimPrefix(card, "bluez_card.")
	for _, s := range sk {
		if strings.HasPrefix(s.name, "bluez_sink."+dev+".") {
			return s, true
		}
	}
	return sinkInfo{}, false
}

// errLate: a switch has taken too long, the rest is left.
var errLate = errors.New("no time left for the sound service")

// until gives every call only the time that is left until end.
func until(end time.Time, ask func(time.Duration, ...string) (string, error)) func(...string) (string, error) {
	return func(args ...string) (string, error) {
		left := min(time.Until(end), pactlFor)
		if left <= 0 {
			return "", errLate
		}
		return ask(left, args...)
	}
}

// keepPlaying runs change (a switch of card) with the streams parked; it
// returns change's error.
func keepPlaying(o parkOps, card string, change func() error) error {
	end := time.Now().Add(o.timeout)
	blind := func() error { // nothing is known about the streams
		if o.idle {
			return errNotKnown
		}
		return change()
	}
	out, err := o.pactl("list", "sinks")
	if err != nil {
		return blind()
	}
	sk := parseSinks(out)
	bt, ok := btSinkOf(sk, card)
	if !ok {
		return blind()
	}
	insOut, err := o.pactl("list", "sink-inputs")
	if err != nil {
		return blind()
	}
	here := map[string]bool{bt.idx: true}
	for _, s := range sk {
		if s.master == bt.name {
			here[s.idx] = true
		}
	}
	var park, paused, players []string
	known, plays := map[string]bool{}, false
	for _, in := range parseInputs(insOut) {
		known[in.id] = true
		if !in.corked && !isEqStream(in) {
			if o.idle && (here[in.sink] || eqGroups[in.props["policy.group"]]) {
				return errPlays // also on another output: a switch would disturb it
			}
			plays = plays || here[in.sink]
		}
		if in.sink != bt.idx {
			continue
		}
		if !isEqStream(in) {
			players = append(players, in.id)
		}
		if in.corked {
			paused = append(paused, in.id)
		} else {
			park = append(park, in.id)
		}
	}
	park = append(park, paused...) // the ones that play first
	if len(park) == 0 && !o.music {
		return change()
	}
	if _, ok := findSink(sk, standinSink); !ok && len(park) > 0 {
		_, err := o.pactl("load-module", "module-null-sink", "sink_name="+standinSink,
			"sink_properties=device.description=Equalizer_stand-in")
		if err != nil {
			log.Printf("bluetooth switch: no stand-in sink: %v", err)
			return change()
		}
	}
	for _, id := range park {
		if _, err := o.pactl("move-sink-input", id, standinSink); err != nil {
			log.Printf("bluetooth switch: park %s: %v", id, err)
		}
	}
	cerr := change()
	dst := ""
	for ; ; o.sleep(parkLook) {
		if out, err := o.pactl("list", "sinks"); err == nil {
			// refused: the old sink still exists; cut off: it may be a new one
			if s, ok := btSinkOf(parseSinks(out), card); ok && (cerr != nil || s.idx != bt.idx) {
				dst = s.name
				break
			}
		}
		if !time.Now().Before(end) {
			break
		}
	}
	back := dst != ""
	if !back && len(park) == 0 {
		return cerr
	} else if !back {
		dst = o.phone()
		log.Printf("bluetooth switch: %s did not come back, moving its music to %s", card, dst)
		if plays {
			for _, p := range o.playing() {
				if err := o.pause(p); err != nil {
					log.Printf("bluetooth switch: pause %s: %v", p, err)
				}
			}
			o.sleep(500 * time.Millisecond) // let them stop: this would be loud on the speaker
		}
		if o.displaced != nil {
			for _, id := range players {
				o.displaced(id, strings.TrimPrefix(card, "bluez_card."))
			}
		}
	}
	if dst == "" {
		o.leave()
		return cerr
	}
	for _, id := range park {
		if _, err := o.pactl("move-sink-input", id, dst); err != nil {
			o.leave() // it ended, or it is still on the stand-in
		}
	}
	if back && o.music {
		o.fetch(known, dst)
	}
	return cerr
}

// leave: somebody has to look at the stand-in, soon and later once more.
func (o parkOps) leave() {
	sweepAgain.Store(true)
	if o.left != nil {
		o.left()
	}
}

// fetch moves the songs that started during the switch to the device: the
// policy sent them there, and it was away.
func (o parkOps) fetch(known map[string]bool, dst string) {
	out, err := o.pactl("list", "sinks")
	if err != nil {
		return
	}
	sk := parseSinks(out)
	bts, on := map[string]bool{}, map[string]bool{}
	for _, s := range sk {
		bts[s.name] = strings.HasPrefix(s.name, "bluez_sink.")
	}
	for _, s := range sk {
		on[s.idx] = bts[s.name] || bts[s.master] // where it belongs
	}
	insOut, err := o.pactl("list", "sink-inputs")
	if err != nil {
		return
	}
	for _, in := range parseInputs(insOut) {
		if !known[in.id] && !on[in.sink] && !isEqStream(in) && eqGroups[in.props["policy.group"]] {
			if _, err := o.pactl("move-sink-input", in.id, dst); err != nil {
				log.Printf("bluetooth switch: move %s to %s: %v", in.id, dst, err)
			}
		}
	}
}

// clearStandin takes the streams away that a switch left behind when the
// sound service hung, or this one was ended in the middle of it: they go back to
// the headphones, or to the phone without them. unload: the stand-in goes too.
func clearStandin(o parkOps, unload bool) {
	out, err := o.pactl("list", "sinks")
	if err != nil {
		return
	}
	sk := parseSinks(out)
	st, ok := findSink(sk, standinSink)
	if !ok {
		return
	}
	dst := ""
	for _, s := range sk {
		if strings.HasPrefix(s.name, "bluez_sink.") {
			dst = s.name
			break
		}
	}
	if dst == "" {
		dst = o.phone()
	}
	insOut, err := o.pactl("list", "sink-inputs")
	if err != nil || dst == "" {
		return
	}
	for _, in := range parseInputs(insOut) {
		if in.sink == st.idx {
			log.Printf("bluetooth switch: %s was left on the stand-in, moving it to %s", in.id, dst)
			if _, err := o.pactl("move-sink-input", in.id, dst); err != nil {
				log.Printf("bluetooth switch: move %s to %s: %v", in.id, dst, err)
				return // better a silent player than one without a sink
			}
		}
	}
	if unload && st.module != "" {
		_, _ = o.pactl("unload-module", st.module)
	}
}

func findSink(sk []sinkInfo, name string) (sinkInfo, bool) {
	for _, s := range sk {
		if s.name == name {
			return s, true
		}
	}
	return sinkInfo{}, false
}

// ---------- MPRIS on the session bus ----------

const mprisPrefix = "org.mpris.MediaPlayer2."

func mprisPlaying() []string {
	if busConn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var names []string
	if err := busConn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		return nil
	}
	var res []string
	for _, n := range names {
		if !strings.HasPrefix(n, mprisPrefix) {
			continue
		}
		// one that hangs must not hold up the others, or the switch
		var v dbus.Variant
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := busConn.Object(n, "/org/mpris/MediaPlayer2").CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0,
			"org.mpris.MediaPlayer2.Player", "PlaybackStatus").Store(&v)
		cancel()
		if err == nil {
			if s, ok := v.Value().(string); ok && s == "Playing" {
				res = append(res, n)
			}
		}
	}
	return res
}

func mprisCall(name, method string) error {
	if busConn == nil {
		return dbus.ErrClosed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return busConn.Object(name, "/org/mpris/MediaPlayer2").CallWithContext(ctx, "org.mpris.MediaPlayer2.Player."+method, 0).Err
}

// liveParkOps: the real sound service and session bus.
func liveParkOps() parkOps {
	return parkOps{
		pactl:   pactlNow, // it must be quick
		playing: mprisPlaying,
		pause:   func(n string) error { return mprisCall(n, "Pause") },
		sleep:   time.Sleep,
		timeout: parkFor,
		phone:   phoneOutput,
		// a switch runs with routeMu held
		displaced: func(id, dev string) { displaced[id] = dev },
		left: sync.OnceFunc(func() {
			time.AfterFunc(2*time.Second, func() {
				routeMu.Lock()
				defer routeMu.Unlock()
				clearStandin(lookingParkOps(), false)
			})
		}),
	}
}

// lookingParkOps is for looks without a switch: from memory when nothing changed.
func lookingParkOps() parkOps {
	o := liveParkOps()
	o.pactl = looks.pactl
	return o
}

// switchCard runs a switch of a Bluetooth card with its streams kept alive;
// routing waits meanwhile, so it does not move the parked streams.
func switchCard(card string, change func() error) error { return parkAndSwitch(card, false, change) }

func parkAndSwitch(card string, idle bool, change func() error) error {
	routeMu.Lock()
	defer routeMu.Unlock()
	o := liveParkOps()
	o.pactl = until(time.Now().Add(parkEnd), pactlIn)
	o.idle = idle
	mu.Lock()
	active := outs.active
	mu.Unlock()
	mods, err := looks.list("modules")
	o.music = err == nil && strings.HasPrefix(routeTarget(mods), "bta2dp") && (!isBtKey(active) || active == cardAddr(card))
	return keepPlaying(o, card, change)
}
