package main

// BlueZ opens the last format that the phone opened on a device again at
// every connection that the phone starts, also when it froze the device or
// the user has chosen another level since. A device that connects by itself
// picks its own format, and BlueZ does not store that. When BlueZ may
// remember a level that must not be opened (btDevice.Forget), the root helper
// sfeq-bt-forget is asked to take that one line out of BlueZ's file, as soon
// as the device is disconnected: BlueZ then starts with plain SBC, the first
// format PulseAudio registers. The request is an empty file whose name holds
// the two addresses, see internal/forget. Pairing keys are never touched.

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"sfeq/internal/forget"
)

const (
	forgetAnswer = 15 * time.Second // the helper has answered by then
	forgetPoke   = 4 * time.Second  // a request it may have missed is touched
	forgetAgain  = 10 * time.Second // after "not now"
	forgetEager  = 20 * time.Second // after a card came or went
	forgetRetry  = 10 * time.Minute // after no answer
	forgetLook   = 2 * time.Second
)

var (
	// look for a disconnected device often until then (Unix nanoseconds)
	forgetSoon atomic.Int64
	// the helper did not answer (not installed or switched off): do not ask
	// or wait for it until then (Unix nanoseconds)
	forgetOff atomic.Int64
	forgets   = forgetter{requests: forget.RequestDir, results: forget.ResultDir, asked: map[string]forgetAsk{}}
)

type forgetAsk struct {
	at      time.Time
	open    bool      // no answer yet
	answers time.Time // the time of the answer that was there before
}

// forgetter asks the helper; only the loop of lookAtForget uses it.
type forgetter struct {
	requests, results string
	asked             map[string]forgetAsk // by device
}

type forgetNews int

const (
	forgetWait forgetNews = iota // still to be done
	forgetDone
	forgetRefused
	forgetSilent // no answer
)

func answerTime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// step asks for a device that is not connected, or looks for the answer.
func (f *forgetter) step(l btLink, now time.Time) forgetNews {
	name, ok := forget.Name(l.adapter, l.addr)
	if !ok {
		return forgetRefused
	}
	req, res := filepath.Join(f.requests, name), filepath.Join(f.results, name)
	a := f.asked[l.addr]
	if a.open {
		t := answerTime(res) // first: the text is never older than it
		b, err := os.ReadFile(res)
		if err == nil && !t.Equal(a.answers) {
			a.open = false
			f.asked[l.addr] = a
			switch strings.TrimSpace(string(b)) {
			case forget.Done:
				return forgetDone
			case forget.Later:
				return forgetWait
			}
			return forgetRefused
		}
		if now.Sub(a.at) < forgetAnswer {
			if now.Sub(a.at) >= forgetPoke {
				touchRequest(req)
			}
			return forgetWait
		}
		_ = os.Remove(req)
		delete(f.asked, l.addr)
		return forgetSilent
	}
	if l.connected || l.music || !a.at.IsZero() && now.Sub(a.at) < forgetAgain {
		return forgetWait
	}
	before := answerTime(res)
	w, err := os.OpenFile(req, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil && !os.IsExist(err) {
		return forgetSilent
	}
	if err == nil {
		w.Close()
	}
	f.asked[l.addr] = forgetAsk{at: now, open: true, answers: before}
	return forgetWait
}

// touchRequest: one that came just when the helper ended started nothing.
func touchRequest(path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}

func forgetIsOff() bool { return time.Now().UnixNano() < forgetOff.Load() }

var forgetRound int // only of the loop

// lookAtForget runs every forgetLook, and really looks every tenth second and
// soon after a card came or went.
func lookAtForget() {
	if forgetRound++; forgetRound%5 == 0 || time.Now().UnixNano() < forgetSoon.Load() {
		checkForget()
	}
}

func checkForget() {
	var addrs []string
	mu.Lock()
	for a, d := range cur.BtDevices {
		if d.Forget {
			addrs = append(addrs, a)
		}
	}
	mu.Unlock()
	if len(addrs) == 0 || forgetIsOff() {
		return
	}
	objs, err := liveBluez.objects()
	links := btLinks(objs)
	ready := false // a BlueZ that is still starting lists nothing
	for _, ifs := range objs {
		_, ok := ifs["org.bluez.Adapter1"]
		ready = ready || ok
	}
	if err != nil || !ready {
		return
	}
	for _, a := range addrs {
		news := forgetDone // no longer paired: BlueZ has forgotten it
		for _, l := range links {
			if l.addr == a {
				news = forgets.step(l, time.Now())
			}
		}
		switch news {
		case forgetWait:
			continue
		case forgetSilent:
			forgetOff.Store(time.Now().Add(forgetRetry).UnixNano())
			log.Printf("bluetooth music: no answer from the helper that makes BlueZ forget a level")
			return
		case forgetDone:
			log.Printf("bluetooth music: BlueZ forgot the last level of a device")
		case forgetRefused:
			log.Printf("bluetooth music: BlueZ's memory of the last level of a device was left as it is")
		}
		saveBtDevice(a, func(d *btDevice) { d.Forget = false })
	}
}
