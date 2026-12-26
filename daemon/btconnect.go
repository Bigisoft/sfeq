package main

// Connecting a device that BlueZ refuses at once.
//
// The phone's Bluetooth chip makes one outgoing connection at a time. While
// an Android app waits for its own low energy device, which may be out of
// reach for a long time, every Connect of ours ends at once with "busy". Such an
// app leaves gaps of a second or so, one or two minutes apart, and a device
// that sits connected-to-nothing in the user's ears does not come back by
// itself. So a connect that is refused at once is repeated until it falls
// into a gap, but not for ever.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	connectAtOnce = time.Second            // refused sooner: nothing was tried
	connectEvery  = 500 * time.Millisecond // shorter than the gaps
	connectFor    = 100 * time.Second      // longer than from one gap to the next
	awakeEvery    = 20 * time.Second       // mce ends it by itself after a minute
)

// inCall: a call rings or runs, or nobody could say. All that would take a
// Bluetooth device away from what it does asks here first.
func inCall() bool {
	if s, err := liveBluez.callState(); err == nil && s != "" && s != "none" {
		return true
	}
	return maybeCall()
}

type connectOps struct {
	try   func() error
	stop  func() string // why not to go on, "": go on
	awake func(on bool)
	wait  func() // it has to wait: the app says so
	now   func() time.Time
	sleep func(time.Duration)
}

type connectEnd int

const (
	connectTried   connectEnd = iota // it connected, or the device did not answer
	connectBusy                      // refused all the time
	connectStopped                   // see connectOps.stop
	connectLater                     // the same, for a call or no answer: to be done after it
)

const (
	stopForCall  = "a call"
	stopNoAnswer = "BlueZ does not answer"
)

// refusedAtOnce: BlueZ did not even try.
func refusedAtOnce(err error, took time.Duration) bool {
	var e dbus.Error
	return took < connectAtOnce && errors.As(err, &e) &&
		(e.Name == "org.bluez.Error.Failed" || e.Name == "org.bluez.Error.InProgress")
}

// connectInAGap tries until BlueZ really tries. The phone stays awake only
// while it is refused.
func connectInAGap(o connectOps) (end connectEnd, why string, err error) {
	began := o.now()
	var awake time.Time
	defer func() {
		if !awake.IsZero() {
			o.awake(false)
		}
	}()
	for {
		if why = o.stop(); why != "" {
			if why == stopForCall || why == stopNoAnswer {
				return connectLater, why, err
			}
			return connectStopped, why, err
		}
		at := o.now()
		if err = o.try(); !refusedAtOnce(err, o.now().Sub(at)) {
			return connectTried, "", err
		}
		switch now := o.now(); {
		case now.Sub(began) >= connectFor:
			return connectBusy, "", err
		case awake.IsZero():
			o.wait()
			fallthrough
		case now.Sub(awake) >= awakeEvery:
			o.awake(true)
			awake = now
		}
		o.sleep(connectEvery)
	}
}

// ---------- live ----------

// keepAwake asks mce not to let the phone sleep. It ends by itself after a
// minute without a new request, also when this service is gone.
// id: mce counts each by itself.
func (b *systemBluez) keepAwake(on bool, id string) {
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		return
	}
	method := "com.nokia.mce.request.req_cpu_keepalive_stop"
	if on {
		method = "com.nokia.mce.request.req_cpu_keepalive_start"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Object("com.nokia.mce", "/com/nokia/mce/request").CallWithContext(ctx, method, 0, id).Err; err != nil {
		log.Printf("bluetooth music: keep the phone awake: %v", err)
	}
}

// connectStop: why the recovery r of a device must not go on connecting it.
func connectStop(r *btRecover, addr string, act recoverAct) string {
	recovery.Lock()
	ours := recovery.run[addr] == r
	recovery.Unlock()
	if !ours {
		return "the user chose something else, or it is over"
	}
	links, err := liveBluez.links()
	if err != nil {
		return stopNoAnswer
	}
	for _, l := range links {
		switch {
		case l.addr != addr:
			continue
		case !l.powered:
			return "Bluetooth is off"
		case act == recoverConnect && l.connected, l.music:
			return "it is connected"
		case act == recoverProfile && !l.connected:
			return "it is gone"
		case inCall():
			return stopForCall
		}
		return ""
	}
	return "it is not paired any more"
}

var connects atomic.Int64

// connectDevice connects the device or its music channel beside the regular
// look, which waits for it.
func connectDevice(r *btRecover, addr string, act recoverAct, try func() error) {
	id := fmt.Sprintf("sfeq_connect_%d", connects.Add(1))
	recovery.Lock()
	r.trying = true
	recovery.Unlock()
	go func() {
		end, why, err := connectInAGap(connectOps{
			try:   try,
			stop:  func() string { return connectStop(r, addr, act) },
			awake: func(on bool) { liveBluez.keepAwake(on, id) },
			wait: func() {
				log.Printf("bluetooth music: %s: %s: refused at once, another Bluetooth connection is being made; trying for up to %v", cardOf(addr), act, connectFor)
				recovery.Lock()
				r.waiting = true
				recovery.Unlock()
			},
			now: time.Now, sleep: time.Sleep,
		})
		switch {
		case why != "":
			log.Printf("bluetooth music: %s: %s: stopped: %s", cardOf(addr), act, why)
		case err != nil:
			log.Printf("bluetooth music: %s: %s: %v", cardOf(addr), act, err)
		}
		recovery.Lock()
		r.tried(end, time.Now())
		recovery.Unlock()
	}()
}
