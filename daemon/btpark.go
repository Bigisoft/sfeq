package main

// Keeping playback alive while a Bluetooth card is switched (codec or
// profile). A switch recreates the card's sink: the streams on it lose
// their sink for a moment, the sound service moves them somewhere else or
// kills them, and the equalizer instance on that sink unloads itself.
// GStreamer players (the media player, flowplayer) then stall.
//
// So around a switch:
//  1. the streams on the Bluetooth sink, among them the equalizer
//     instance's own stream (so that instance and the players on it
//     survive), are parked on a silent stand-in sink;
//  2. the switch runs;
//  3. once the card's new sink exists they are moved onto it at once, the
//     ones that play first: PulseAudio suspends a sink that is idle for a
//     second, which stops the stream it has just started. If the sink does
//     not come back in time, the players are paused (MPRIS), as when
//     headphones are pulled out, and the streams go onto the phone's
//     output, so nothing stays parked; if the switch was refused, back
//     onto the old sink;
// Music that starts meanwhile, a new stream or one the user lets go on, waits
// on the stand-in too and is not heard on the phone's speaker.
//
// A switch that is nobody's wish of the moment (btcodec.go) is only done while
// nothing plays (idle), and is left for later when something started in the
// last moment. The stand-in is suspended for it: a player started during the
// switch waits there instead of playing on unheard.
//
// The stand-in stays loaded for the next switch: every sink that comes or
// goes brings the sound service closer to where it finds no Bluetooth device
// any more (soundrun.go), and an unused one sleeps.
//
// A device that hangs blocks the sound service for more than 20 seconds.
// Every call is cut off then, so step 3 waits until it answers again:
// a player left on the stand-in would play on without a sound.
//
// The players are not paused for the switch itself: mpris-proxy passes
// every pause and play on to the headphones (AVRCP), which would get them
// in the middle of their switch. About a second of the music goes to the
// stand-in instead, unheard.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

const standinSink = "sink.sfeq_standin"

type parkOps struct {
	pactl   func(args ...string) (string, error)
	playing func() []string // MPRIS players that play now
	pause   func(name string) error
	sleep   func(time.Duration)
	timeout time.Duration // how long to wait for the new sink
	blocked time.Duration // how long to wait for a sound service that hangs
	phone   func() string // the phone's own output
	// a player had to leave the device's output; nil: nobody wants to know
	displaced func(id, dev string)
	paused    func(players []string) // these were paused; nil: the same
	born      func() uint64          // counts the streams that appeared; nil: they do not belong on the device
	idle      bool                   // only when nothing plays there
}

// errPlays: an idle switch was not made, because something plays.
var errPlays = errors.New("music is playing")

// errNotKnown: the same, because the sound service gave no answer.
var errNotKnown = fmt.Errorf("%w, or not: no answer", errPlays)

// pauseWait: so long the players may take to stop their streams.
const pauseWait = 1500 * time.Millisecond

// standinAsleep: the stand-in is, or may be, suspended by a switch. At the start
// too, as one may have been cut short by a crash.
// eqAsleep: the same of the equalizer of a device.
var standinAsleep, eqAsleep atomic.Bool

func init() { standinAsleep.Store(true); eqAsleep.Store(true) }

func wakeEqs(o parkOps, sk []sinkInfo) {
	if !eqAsleep.Load() {
		return
	}
	for _, s := range sk {
		if strings.HasPrefix(s.name, btPrefix) && !o.pactlOK("suspend-sink", s.name, "0") {
			return
		}
	}
	eqAsleep.Store(false)
}

// wakeStandin asks only then: a call that changes something makes the regular
// look go on (soundlook.go).
func wakeStandin(o parkOps) {
	if standinAsleep.Load() && o.pactlOK("suspend-sink", standinSink, "0") {
		standinAsleep.Store(false)
	}
}

func (o parkOps) pactlOK(args ...string) bool {
	_, err := o.pactl(args...)
	return err == nil
}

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

// keepPlaying runs change (a switch of card) with the streams parked; it
// returns change's error.
func keepPlaying(o parkOps, card string, change func() error) error {
	out, err := o.pactl("list", "sinks")
	if err != nil {
		if o.idle {
			return errNotKnown
		}
		return change()
	}
	sk := parseSinks(out)
	bt, ok := btSinkOf(sk, card)
	if !ok {
		return change()
	}
	born := func() uint64 {
		if o.born == nil {
			return 0
		}
		return o.born()
	}
	count := born()
	insOut, err := o.pactl("list", "sink-inputs")
	if err != nil {
		if o.idle {
			return errNotKnown
		}
		return change()
	}
	var park, paused, players []string
	here, known := map[string]bool{bt.idx: true}, map[string]bool{}
	plays, elsewhere := false, false // a player plays on the device, on another output
	for _, s := range sk {
		if s.master == bt.name {
			here[s.idx] = true
		}
	}
	for _, in := range parseInputs(insOut) {
		known[in.id] = true
		if !in.corked && !isEqStream(in) {
			plays = plays || here[in.sink]
			elsewhere = elsewhere || !here[in.sink] && eqGroups[in.props["policy.group"]]
		}
		if in.sink == bt.idx && !isEqStream(in) {
			players = append(players, in.id)
		}
		switch {
		case in.sink != bt.idx:
		case in.corked:
			paused = append(paused, in.id)
		default:
			park = append(park, in.id)
		}
	}
	if o.idle && (plays || elsewhere) { // a switch would disturb that one too
		return errPlays
	}
	park = append(park, paused...) // the ones that play first
	if len(park) == 0 && o.born == nil {
		return change()
	}
	if _, ok := findSink(sk, standinSink); !ok {
		_, err := o.pactl("load-module", "module-null-sink", "sink_name="+standinSink,
			"sink_properties=device.description=Equalizer_stand-in")
		if err != nil {
			log.Printf("bluetooth switch: no stand-in sink: %v", err)
			return change()
		}
	}
	if !plays {
		if standinAsleep.Store(true); !o.pactlOK("suspend-sink", standinSink, "1") {
			wakeStandin(o)
		}
		defer wakeStandin(o)
	} else {
		wakeStandin(o)
	}
	parkOne := func(id string) {
		if _, err := o.pactl("move-sink-input", id, standinSink); err != nil {
			log.Printf("bluetooth switch: park %s: %v", id, err)
		}
	}
	for _, id := range park {
		parkOne(id)
	}
	// adopt parks a song that started meanwhile: it has no output of its own
	// there. One that is on a Bluetooth output is where it belongs.
	adopt := func(sk []sinkInfo) {
		n := born()
		if n == count {
			return
		}
		insOut, err := o.pactl("list", "sink-inputs")
		if err != nil {
			return
		}
		count = n
		bts, on := map[string]bool{}, map[string]bool{}
		for _, s := range sk {
			bts[s.name] = strings.HasPrefix(s.name, "bluez_sink.")
		}
		for _, s := range sk {
			on[s.idx] = bts[s.name] || bts[s.master]
		}
		for _, in := range parseInputs(insOut) {
			if !known[in.id] && !on[in.sink] && !isEqStream(in) && eqGroups[in.props["policy.group"]] {
				known[in.id], plays = true, true
				parkOne(in.id)
				park, players = append(park, in.id), append(players, in.id)
			}
		}
	}
	cerr := change()
	// answer repeats a call while the sound service hangs
	hangs := time.Now().Add(o.blocked)
	answer := func(args ...string) (string, error) {
		for {
			out, err := o.pactl(args...)
			if err == nil || errors.Is(err, errNoRouteOutput) || !time.Now().Before(hangs) {
				return out, err
			}
			o.sleep(250 * time.Millisecond)
		}
	}
	dst, end := "", time.Time{}
	for end.IsZero() || time.Now().Before(end) {
		out, err := answer("list", "sinks")
		if err != nil {
			break
		}
		// refused: the old sink still exists; cut off: it may be a new one
		sk := parseSinks(out)
		if s, ok := btSinkOf(sk, card); ok && (cerr != nil || s.idx != bt.idx) {
			dst = s.name
			adopt(sk) // the last ones; from now on they start on the device
			break
		}
		if end.IsZero() {
			end = time.Now().Add(o.timeout) // it answers: from now on
		}
		adopt(sk)
		o.sleep(50 * time.Millisecond)
	}
	if dst == "" {
		dst = o.phone()
		log.Printf("bluetooth switch: %s did not come back, pausing its music and moving it to %s", card, dst)
		var stopped, playing []string
		if plays || !elsewhere { // music only on another output plays on
			playing = o.playing()
		}
		for _, p := range playing {
			if err := o.pause(p); err != nil {
				log.Printf("bluetooth switch: pause %s: %v", p, err)
			} else {
				stopped = append(stopped, p)
			}
		}
		if o.paused != nil && len(stopped) > 0 {
			o.paused(stopped)
		}
		if o.displaced != nil {
			for _, id := range players {
				o.displaced(id, strings.TrimPrefix(card, "bluez_card."))
			}
		}
		o.sleep(200 * time.Millisecond) // let the players cork their streams
		for end := time.Now().Add(pauseWait); len(stopped) > 0 && time.Now().Before(end); o.sleep(200 * time.Millisecond) {
			// what plays on would be loud on the speaker
			insOut, err := answer("list", "sink-inputs")
			if err != nil || !slices.ContainsFunc(parseInputs(insOut), func(in input) bool {
				return !in.corked && !isEqStream(in) && (slices.Contains(park, in.id) || slices.Contains(players, in.id))
			}) {
				break
			}
		}
	}
	if dst != "" {
		for _, id := range park {
			_, _ = o.pactl("move-sink-input", id, dst) // it may have ended
		}
	}
	// whatever is still there
	if out, err := answer("list", "sinks"); err == nil && dst != "" {
		adopt(parseSinks(out)) // its event may have come late
		if st, ok := findSink(parseSinks(out), standinSink); ok {
			if insOut, err := answer("list", "sink-inputs"); err == nil {
				ins := parseInputs(insOut)
				for _, in := range ins {
					if in.sink != st.idx {
						continue
					}
					if _, err := o.pactl("move-sink-input", in.id, dst); err != nil {
						log.Printf("bluetooth switch: move %s to %s: %v", in.id, dst, err)
					}
				}
				// Music that started while the stand-in was suspended can leave
				// the equalizer running with its own stream paused. Suspending and
				// resuming its output sets that right.
				for _, eq := range stalledEqs(sk, ins) {
					if s, ok := findSink(sk, eq); ok && s.master == bt.name {
						log.Printf("bluetooth switch: waking %s", eq)
						eqAsleep.Store(true) // until it is known to be awake
						_, _ = o.pactl("suspend-sink", eq, "1")
						if _, err := answer("suspend-sink", eq, "0"); err != nil {
							log.Printf("bluetooth switch: wake %s: %v", eq, err)
						} else {
							eqAsleep.Store(false)
						}
					}
				}
			}
		}
	}
	return cerr
}

// clearStandin takes the streams away that a switch left behind when the
// service was killed in the middle of it: they go back to the headphones, or
// to the phone without them. unload: the stand-in goes too.
func clearStandin(o parkOps, unload bool) {
	out, err := o.pactl("list", "sinks")
	if err != nil {
		return
	}
	sk := parseSinks(out)
	wakeEqs(o, sk)
	st, ok := findSink(sk, standinSink)
	if !ok {
		return
	}
	wakeStandin(o)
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
		pactl:   pactlNow, // the music is parked, so no gap is heard, and it must be quick
		playing: mprisPlaying,
		pause:   func(n string) error { return mprisCall(n, "Pause") },
		sleep:   time.Sleep,
		timeout: 5 * time.Second,
		blocked: 40 * time.Second,
		phone:   phoneOutput,
		// a switch runs with routeMu held
		displaced: func(id, dev string) { displaced[id] = dev },
		born:      looks.births,
	}
}

// lookingParkOps is for looks without a switch: from memory when nothing changed.
func lookingParkOps() parkOps {
	o := liveParkOps()
	o.pactl = looks.pactl
	return o
}

// switchCard runs a switch of a Bluetooth card with playback kept alive;
// routing waits meanwhile, so it does not move the parked streams.
func switchCard(card string, change func() error) error { return parkAndSwitch(card, false, change) }

func parkAndSwitch(card string, idle bool, change func() error) error {
	routeMu.Lock()
	defer routeMu.Unlock()
	o := liveParkOps()
	o.idle = idle
	mu.Lock()
	active := outs.active
	mu.Unlock()
	if mods, err := looks.list("modules"); err != nil || !strings.HasPrefix(routeTarget(mods), "bta2dp") || isBtKey(active) && active != cardAddr(card) {
		o.born = nil // music goes elsewhere
	}
	o.paused = func(players []string) { holdMusic(cardAddr(card), players) }
	return keepPlaying(o, card, func() error {
		noteSwitch(card)
		return change()
	})
}
