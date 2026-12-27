package main

// "Restart sound": what helps when the sound service gets nothing through to
// BlueZ any more (soundrun.go), without restarting the phone. It runs only
// when the user taps it, in the app or in a notification, never during a
// call or a recording, nor while a Bluetooth device for music is connected.
// The steps are a unit of their own (config/sfeq-restart-sound.service),
// because this service is one of the things restarted.
//
// The sound service offers a device its music profile only if BlueZ knew the
// sound service's own endpoints when it found the device. One that stays
// connected is found first, and is left without that profile until it connects
// again; music that is sent to it then ends the sound service. So the user
// disconnects it first, whether it has sound or not.
//
// The players are paused first and stay so: the headphones' output comes
// back some seconds after the sound, and until then the music would play
// from the phone's speaker.

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const restartUnit = "sfeq-restart-sound.service"

type restartOps struct {
	pactl     func(args ...string) (string, error)
	callState func() (string, error) // of the phone's modem, "none" without a call
	playing   func() []string
	pause     func(name string) error
	play      func(name string) error
	sleep     func(time.Duration)
	start     func() error
	// the name of a Bluetooth device for music that is connected, "": none
	bluetooth func() (string, error)
}

const (
	restartWithDevice  = " is connected. Disconnect it first, then restart the sound, then connect it again."
	restartNoBluetooth = "Bluetooth does not answer, so it is not known whether a device is connected. Try again in a moment."
	restartInCall      = "Not now: there is a call. Try again after it."
	restartInRecording = "Not now: something is recording. Try again when it has ended."
	restartNoAnswer    = "The sound system does not answer, so it is not known whether a call or a recording is running. Try again in a moment."
	restartFailed      = "The sound could not be restarted."
)

// restartRefusal says why the sound must not be restarted now, "": it may.
func restartRefusal(o restartOps) string {
	// a restart takes the audio chip's driver along: a call would go silent
	s, noState := o.callState()
	if noState != nil {
		log.Printf("restart sound: call state: %v", noState) // the cards' profiles tell too
	} else if s != "none" {
		return restartInCall
	}
	var out [4]string
	for i, what := range []string{"cards", "sink-inputs", "modules", "source-outputs"} {
		var err error
		if out[i], err = o.pactl("list", what); errors.Is(err, errNoRouteOutput) {
			continue // music without an output: a restart is what helps, and the rest tells of calls
		} else if err != nil {
			return restartNoAnswer
		}
	}
	for _, c := range parseCards(out[0]) {
		// headphones may stay in their call profile without a call
		if strings.HasPrefix(c.active, "voicecall") || noState != nil && (c.active == "handsfree_head_unit" || c.active == "headset_head_unit") {
			return restartInCall
		}
	}
	for _, in := range parseInputs(out[1]) {
		if strings.HasSuffix(in.props["policy.group"], "call") {
			return restartInCall
		}
	}
	if callRoute(routeTarget(out[2])) {
		return restartInCall
	}
	for _, l := range strings.Split(out[3], "\n") {
		if m := reCorked.FindStringSubmatch(l); m != nil && m[1] != "yes" {
			return restartInRecording
		}
	}
	// last, so that hardly any time is left for one to connect
	d, err := o.bluetooth()
	if err != nil {
		log.Printf("restart sound: BlueZ: %v", err)
		return restartNoBluetooth
	}
	if d != "" {
		return "Not now: " + d + restartWithDevice
	}
	return ""
}

// logged is a refusal without the name of a device.
func logged(no string) string {
	if strings.HasSuffix(no, restartWithDevice) {
		return "a Bluetooth device is connected"
	}
	return no
}

// restartSound starts it and returns why not, "": it is on its way.
func restartSound(o restartOps) string {
	if no := restartRefusal(o); no != "" {
		log.Printf("restart sound: refused: %s", logged(no))
		return no
	}
	log.Printf("restart sound: asked for by the user")
	paused := o.playing()
	for _, p := range paused {
		if err := o.pause(p); err != nil {
			log.Printf("restart sound: pause %s: %v", p, err)
		}
	}
	if len(paused) > 0 {
		o.sleep(300 * time.Millisecond) // let them stop their streams
	}
	// a player may have taken its time
	if no := restartRefusal(o); no != "" {
		if no != restartInCall {
			for _, p := range paused {
				if err := o.play(p); err != nil {
					log.Printf("restart sound: play %s: %v", p, err)
				}
			}
		}
		log.Printf("restart sound: refused: %s", logged(no))
		return no
	}
	if err := o.start(); err != nil {
		log.Printf("restart sound: %v", err)
		return restartFailed
	}
	return ""
}

// pendingFor: a music channel that is being started for longer than this hangs.
const pendingFor = 20 * time.Second

// pendings: since when the channels are pending, as far as somebody looked.
type pendings struct {
	sync.Mutex
	m map[string]struct{ first, last time.Time }
}

// long: this one is pending for longer than it takes to start. It is locked by
// the caller.
func (p *pendings) long(addr string, pending bool, now time.Time) bool {
	if !pending {
		delete(p.m, addr)
		return false
	}
	if p.m == nil {
		p.m = map[string]struct{ first, last time.Time }{}
	}
	t, ok := p.m[addr]
	if !ok || now.Sub(t.last) > 3*pendingFor { // nobody looked for long: another start
		t.first = now
	}
	t.last = now
	p.m[addr] = t
	return now.Sub(t.first) >= pendingFor
}

func linkName(l btLink) string {
	if l.name == "" {
		return "a Bluetooth device"
	}
	return l.name
}

var pendingSince pendings

// connectedDevice is for restartOps.bluetooth. Whether it has sound does not
// matter.
func connectedDevice(links []btLink) string {
	for _, l := range links {
		if l.connected {
			return linkName(l)
		}
	}
	return ""
}

// firstOf puts the device that plays first: of several it is the one named.
func firstOf(links []btLink, plays string) {
	if i := slices.IndexFunc(links, func(l btLink) bool { return l.addr == plays }); i > 0 {
		links[0], links[i] = links[i], links[0]
	}
}

func liveConnectedDevice() (string, error) {
	links, err := liveBluez.links()
	if bluezGone(err) {
		return "", nil // Bluetooth does not run, so nothing is connected
	}
	if err != nil {
		return "", err
	}
	mu.Lock()
	plays := outs.active
	mu.Unlock()
	firstOf(links, plays)
	return connectedDevice(links), nil
}

// callState asks mce, which knows of calls on the modem.
func (b *systemBluez) callState() (string, error) {
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		return "", dbus.ErrClosed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var state, kind string
	err := conn.Object("com.nokia.mce", "/com/nokia/mce/request").CallWithContext(ctx,
		"com.nokia.mce.request.get_call_state", 0).Store(&state, &kind)
	return state, err
}

func startRestartUnit() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "--user", "--no-block", "start", restartUnit).Run()
}

func liveRestartOps() restartOps {
	return restartOps{
		pactl:     pactl,
		callState: liveBluez.callState,
		playing:   mprisPlaying,
		pause:     func(n string) error { return mprisCall(n, "Pause") },
		play:      func(n string) error { return mprisCall(n, "Play") },
		sleep:     time.Sleep,
		start:     startRestartUnit,
		bluetooth: liveConnectedDevice,
	}
}

// RestartSound restarts the sound for the user's tap and returns why not,
// "": it is on its way. from is "app", which shows the answer itself, or
// "notification", which gets another one.
func (api) RestartSound(from string) (string, *dbus.Error) {
	no := restartSound(liveRestartOps())
	if no != "" && from == "notification" {
		if err := notifyRestart("Sound not restarted", no); err != nil {
			log.Printf("restart sound: notification: %v", err)
		}
	}
	return no, nil
}
