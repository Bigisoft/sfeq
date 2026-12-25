package main

// Keeping playback alive while a Bluetooth card is switched (codec or
// profile). A switch recreates the card's sink: the streams on it lose
// their sink for a moment, the sound service moves them somewhere else or
// kills them, and the equalizer instance on that sink unloads itself.
// GStreamer players (the media player, flowplayer) then stall.
//
// So around a switch:
//  1. media players that play are paused over MPRIS (always, not only as
//     a fallback: the switch is silent for about a second anyway, and a
//     paused player cannot stall or play out of the phone's speaker);
//  2. the streams on the Bluetooth sink, among them the equalizer
//     instance's own stream (so that instance and the players on it
//     survive), are parked on a silent stand-in sink;
//  3. the switch runs;
//  4. once the card's new sink exists they are moved onto it; if it does
//     not come back in time, onto the phone's output, so nothing stays
//     parked; if the switch was refused, back onto the old sink;
//  5. the stand-in is unloaded and the paused players resume.
// Apps without MPRIS (Android apps) are covered by the parking alone.

import (
	"context"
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
	play    func(name string) error
	sleep   func(time.Duration)
	timeout time.Duration // how long to wait for the new sink
	phone   func() string // the phone's own output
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

// keepPlaying runs change (a switch of card) with the streams parked and
// the players paused; it returns change's error.
func keepPlaying(o parkOps, card string, change func() error) error {
	paused := []string{}
	for _, p := range o.playing() {
		if err := o.pause(p); err == nil {
			paused = append(paused, p)
		}
	}
	defer func() {
		for _, p := range paused {
			if err := o.play(p); err != nil {
				log.Printf("bluetooth switch: resume %s: %v", p, err)
			}
		}
	}()
	if len(paused) > 0 {
		o.sleep(200 * time.Millisecond) // let the players cork their streams
	}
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
	var park []string
	for _, in := range parseInputs(insOut) {
		if in.sink == bt.idx {
			park = append(park, in.id)
		}
	}
	if len(park) == 0 {
		return change()
	}
	loaded := ""
	if _, ok := findSink(sk, standinSink); !ok {
		mod, err := o.pactl("load-module", "module-null-sink", "sink_name="+standinSink,
			"sink_properties=device.description=Equalizer_stand-in")
		if err != nil {
			log.Printf("bluetooth switch: no stand-in sink: %v", err)
			return change()
		}
		loaded = strings.TrimSpace(mod)
	}
	for _, id := range park {
		if _, err := o.pactl("move-sink-input", id, standinSink); err != nil {
			log.Printf("bluetooth switch: park %s: %v", id, err)
		}
	}
	cerr := change()
	dst := bt.name
	if cerr == nil {
		dst = ""
		for end := time.Now().Add(o.timeout); time.Now().Before(end); o.sleep(100 * time.Millisecond) {
			if out, err := o.pactl("list", "sinks"); err == nil {
				if s, ok := btSinkOf(parseSinks(out), card); ok && s.idx != bt.idx {
					dst = s.name
					break
				}
			}
		}
		if dst == "" {
			dst = o.phone()
			log.Printf("bluetooth switch: %s did not come back, moving the music to %s", card, dst)
		}
	}
	// move back what is still parked
	if out, err := o.pactl("list", "sinks"); err == nil {
		if st, ok := findSink(parseSinks(out), standinSink); ok {
			if insOut, err := o.pactl("list", "sink-inputs"); err == nil {
				for _, in := range parseInputs(insOut) {
					if in.sink == st.idx && dst != "" {
						if _, err := o.pactl("move-sink-input", in.id, dst); err != nil {
							log.Printf("bluetooth switch: move %s to %s: %v", in.id, dst, err)
						}
					}
				}
			}
		}
	}
	if loaded != "" {
		if _, err := o.pactl("unload-module", loaded); err != nil {
			log.Printf("bluetooth switch: unload the stand-in: %v", err)
		}
	}
	return cerr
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
		v, err := busConn.Object(n, "/org/mpris/MediaPlayer2").GetProperty("org.mpris.MediaPlayer2.Player.PlaybackStatus")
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
		pactl:   pactl,
		playing: mprisPlaying,
		pause:   func(n string) error { return mprisCall(n, "Pause") },
		play:    func(n string) error { return mprisCall(n, "Play") },
		sleep:   time.Sleep,
		timeout: 5 * time.Second,
		phone:   phoneOutput,
	}
}

// switchCard runs a switch of a Bluetooth card with playback kept alive;
// routing waits meanwhile, so it does not move the parked streams.
func switchCard(card string, change func() error) error {
	routeMu.Lock()
	defer routeMu.Unlock()
	return keepPlaying(liveParkOps(), card, change)
}
