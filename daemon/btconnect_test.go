package main

import (
	"errors"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

var errBusy = dbus.Error{Name: "org.bluez.Error.Failed", Body: []interface{}{"br-connection-unknown"}}

type gapWorld struct {
	now             time.Time
	tries           int
	awakeOn, awake  int
	awakeOff, waits int
}

func (w *gapWorld) at() time.Duration { return w.now.Sub(time.Unix(0, 0)) }

// ops: try answers at once or after a while, stop may end it.
func (w *gapWorld) ops(try func(at time.Duration) (time.Duration, error), stop func(at time.Duration) string) connectOps {
	w.now = time.Unix(0, 0)
	return connectOps{
		try: func() error {
			w.tries++
			took, err := try(w.at())
			w.now = w.now.Add(took)
			return err
		},
		stop: func() string { return stop(w.at()) },
		awake: func(on bool) {
			if on {
				w.awakeOn++
			} else {
				w.awakeOff++
			}
		},
		wait:  func() { w.waits++ },
		now:   func() time.Time { return w.now },
		sleep: func(d time.Duration) { w.now = w.now.Add(d) },
	}
}

func never(time.Duration) string { return "" }

func TestConnectFallsIntoTheGap(t *testing.T) {
	var w gapWorld
	gap := 90 * time.Second
	end, _, err := connectInAGap(w.ops(func(at time.Duration) (time.Duration, error) {
		if at >= gap && at < gap+1300*time.Millisecond {
			return 2 * time.Second, nil
		}
		return 10 * time.Millisecond, errBusy
	}, never))
	if end != connectTried || err != nil {
		t.Fatalf("not connected: %v %v after %v", end, err, w.at())
	}
	if w.waits != 1 || w.awakeOn < 3 || w.awakeOff != 1 {
		t.Errorf("told %d times, kept awake %d times, let go %d times", w.waits, w.awakeOn, w.awakeOff)
	}
}

func TestConnectIsNotRepeatedForNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		took time.Duration
		err  error
	}{
		{"it connects", 2 * time.Second, nil},
		{"the device does not answer", 5 * time.Second, dbus.Error{Name: "org.bluez.Error.Failed", Body: []interface{}{"br-connection-page-timeout"}}},
		{"another error at once", 0, dbus.Error{Name: "org.bluez.Error.AlreadyConnected"}},
		{"no bus", 0, errors.New("closed")},
	} {
		var w gapWorld
		end, _, _ := connectInAGap(w.ops(func(time.Duration) (time.Duration, error) { return c.took, c.err }, never))
		if end != connectTried || w.tries != 1 || w.awakeOn+w.waits != 0 {
			t.Errorf("%s: end %v after %d tries, awake %d", c.name, end, w.tries, w.awakeOn)
		}
	}
}

func TestConnectEnds(t *testing.T) {
	busy := func(time.Duration) (time.Duration, error) { return 10 * time.Millisecond, errBusy }
	var w gapWorld
	if end, _, _ := connectInAGap(w.ops(busy, never)); end != connectBusy || w.at() < connectFor || w.at() > connectFor+time.Second || w.awakeOff != 1 {
		t.Errorf("always busy: end %v after %v, let go %d times", end, w.at(), w.awakeOff)
	}
	w = gapWorld{}
	end, why, _ := connectInAGap(w.ops(busy, func(at time.Duration) string {
		if at > 7*time.Second {
			return stopForCall
		}
		return ""
	}))
	if end != connectLater || why != stopForCall || w.at() > 8*time.Second || w.awakeOff != 1 {
		t.Errorf("a call: end %v %q after %v", end, why, w.at())
	}
	w = gapWorld{}
	if connectInAGap(w.ops(busy, func(time.Duration) string { return stopForCall })); w.tries != 0 {
		t.Error("nothing may be tried during a call")
	}
}

// The regular look does nothing while the device is being connected, and
// then goes on from there.
func TestRecoveryWaitsForTheConnect(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	begin := func() *btRecover {
		return &btRecover{name: "Buds", stage: 3, since: t0, ours: true, trying: true}
	}
	r := begin()
	for s := 2; s < 100; s += 2 {
		if a := r.next(unlinked, at(s)); a != recoverWait {
			t.Fatalf("after %d s: %s", s, a)
		}
	}
	r.tried(connectTried, at(100))
	if a := r.next(unlinked, at(116)); a != recoverConnect {
		t.Errorf("the device did not answer: once more, got %q", a)
	}
	r = begin()
	r.tried(connectBusy, at(100))
	if a := r.next(unlinked, at(116)); a != recoverGiveUp {
		t.Errorf("refused all the time: give up, got %q", a)
	}
	r = begin()
	r.tried(connectLater, at(20))
	call := unlinked
	call.call = true
	r.next(call, at(60))
	if a := r.next(unlinked, at(66)); a != recoverConnect {
		t.Errorf("after the call: connect, got %q", a)
	}
	r = begin()
	r.tried(connectStopped, at(20)) // it came by itself, without music
	for s := 20; s < 35; s += 2 {
		if a := r.next(lost, at(s)); a != recoverWait {
			t.Errorf("it is connected: nothing to connect, got %q", a)
		}
	}
	if a := r.next(lost, at(36)); a != recoverGiveUp {
		t.Errorf("connected but without music: %q", a)
	}
	// the music channel is refused: the device stays connected
	r = &btRecover{name: "Buds", stage: 1, since: t0, trying: true}
	r.tried(connectBusy, at(100))
	for s := 100; s < 130; s += 2 {
		if a := r.next(lost, at(s)); a == recoverGiveUp {
			break
		} else if a != recoverWait {
			t.Fatalf("the phone refuses connects: %q", a)
		}
	}
	r = begin()
	if a := r.next(recoverView{known: true}, at(4)); a != recoverStop {
		t.Errorf("Bluetooth is off: %q", a)
	}
}

// While it waits the device is not connected, but the app must say why it is
// silent.
func TestWaitingDeviceIsShown(t *testing.T) {
	recovery.Lock()
	old := recovery.run
	recovery.run = map[string]*btRecover{
		earbuds:   {name: "Buds", trying: true, waiting: true},
		soundcore: {name: "Box", trying: true},
	}
	got := withWaiting([]btSilent{{Addr: soundcore, Name: "Box", Working: true}})
	recovery.run = old
	recovery.Unlock()
	if len(got) != 2 || got[0].Waiting || got[1] != (btSilent{Addr: earbuds, Name: "Buds", Working: true, Waiting: true}) {
		t.Errorf("%+v", got)
	}
}
