// Music during app calls.
//
// While an App Support app (Discord, Teams, ...) holds a call, the volume
// keys set the call volume, which the policy applies to the call's own
// stream; media keeps its own volume and the keys cannot reach it. So the
// user sets a music level for app calls (top menu bar or the app), and the
// plugin turns the music down by that much inside the equalizer sink while
// a call runs (value [17] of the bands file). Stream volumes, the volume
// bar and the saved media volume are never touched, the music can only get
// quieter than its normal volume, and when the call ends (or the service
// stops) the plugin simply stops turning it down. The call voice does not
// go through the equalizer sink, so it is never affected. Phone calls over
// the mobile network stop media anyway.
package main

import (
	"log"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
)

var (
	appCall atomic.Bool // an app call is running
	busConn *dbus.Conn  // for the CallChanged signal
)

// callLevel is the music level during app calls, 0..100 % of the normal
// volume (100 when not set).
func callLevel(s settings) int {
	if s.CallMusic == nil {
		return 100
	}
	return *s.CallMusic
}

// callDuck is what the plugin gets: how far to turn the music down now,
// 0..1, on a squared (loudness-like) curve: 50 % is about -12 dB.
func callDuck(s settings) float32 {
	if !appCall.Load() {
		return 0
	}
	g := float32(callLevel(s)) / 100
	return 1 - g*g
}

// checkCallMusic runs after every stream change.
func checkCallMusic() {
	if limited.Load() {
		return
	}
	out, err := looks.list("sink-inputs")
	if err != nil {
		return // as before, until it can be told
	}
	call := false
	for _, in := range parseInputs(out) {
		if in.props["policy.group"] == "aliencall" {
			call = true
			break
		}
	}
	if setAppCall(call); call && limited.Load() {
		callEnded() // the module went meanwhile
	}
}

// callEnded: the music is not turned down any more.
func callEnded() { setAppCall(false) }

func setAppCall(call bool) {
	if appCall.Swap(call) == call {
		return
	}
	log.Printf("call music: app call %s", map[bool]string{true: "started", false: "ended"}[call])
	if err := writeSounds(); err != nil {
		log.Printf("bands: %v", err)
	}
	if busConn != nil {
		_ = busConn.Emit("/org/sfeq", "org.sfeq.CallChanged", call)
	}
}

// SetCallMusic sets and saves the music level for app calls, 0..100 % of
// the normal music volume, and applies it at once while a call runs.
func (api) SetCallMusic(p int32) *dbus.Error {
	v := int(clamp(float64(p), 0, 100))
	mu.Lock()
	cur.CallMusic = &v
	mu.Unlock()
	return storeSounds()
}
