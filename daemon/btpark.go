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
	"log"
	"strings"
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
		return change()
	}
	sk := parseSinks(out)
	bt, ok := btSinkOf(sk, card)
	if !ok {
		return change()
	}
	insOut, err := o.pactl("list", "sink-inputs")
	if err != nil {
		return change()
	}
	var park, paused, players []string
	for _, in := range parseInputs(insOut) {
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
	park = append(park, paused...) // the ones that play first
	if len(park) == 0 {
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
	for _, id := range park {
		if _, err := o.pactl("move-sink-input", id, standinSink); err != nil {
			log.Printf("bluetooth switch: park %s: %v", id, err)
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
		if s, ok := btSinkOf(parseSinks(out), card); ok && (cerr != nil || s.idx != bt.idx) {
			dst = s.name
			break
		}
		if end.IsZero() {
			end = time.Now().Add(o.timeout) // it answers: from now on
		}
		o.sleep(50 * time.Millisecond)
	}
	if dst == "" {
		dst = o.phone()
		log.Printf("bluetooth switch: %s did not come back, pausing the music and moving it to %s", card, dst)
		for _, p := range o.playing() {
			if err := o.pause(p); err != nil {
				log.Printf("bluetooth switch: pause %s: %v", p, err)
			}
		}
		if o.displaced != nil {
			for _, id := range players {
				o.displaced(id, strings.TrimPrefix(card, "bluez_card."))
			}
		}
		o.sleep(200 * time.Millisecond) // let the players cork their streams
	}
	if dst != "" {
		for _, id := range park {
			_, _ = o.pactl("move-sink-input", id, dst) // it may have ended
		}
	}
	// whatever is still there
	if out, err := answer("list", "sinks"); err == nil && dst != "" {
		if st, ok := findSink(parseSinks(out), standinSink); ok {
			if insOut, err := answer("list", "sink-inputs"); err == nil {
				for _, in := range parseInputs(insOut) {
					if in.sink != st.idx {
						continue
					}
					if _, err := o.pactl("move-sink-input", in.id, dst); err != nil {
						log.Printf("bluetooth switch: move %s to %s: %v", in.id, dst, err)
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
		pactl:   pactlNow, // the music is parked, so no gap is heard, and it must be quick
		playing: mprisPlaying,
		pause:   func(n string) error { return mprisCall(n, "Pause") },
		sleep:   time.Sleep,
		timeout: 5 * time.Second,
		blocked: 40 * time.Second,
		phone:   phoneOutput,
		// a switch runs with routeMu held
		displaced: func(id, dev string) { displaced[id] = dev },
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
func switchCard(card string, change func() error) error {
	routeMu.Lock()
	defer routeMu.Unlock()
	return keepPlaying(liveParkOps(), card, change)
}
