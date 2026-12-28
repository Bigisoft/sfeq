package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeAudio plays the sound service for the parking tests: a Bluetooth
// sink with an equalizer instance on it, a player directly on the
// Bluetooth sink (an app the equalizer does not handle) and one on the
// equalizer. switch-codec recreates the Bluetooth sink with a new index.
type fakeAudio struct {
	btIdx     string
	btGone    bool // the switch never brings the sink back
	standin   bool
	standinOf string            // module index
	where     map[string]string // stream id -> sink index
	log       []string
	corked    string   // a stream that is paused
	cmds      []string // every call, also the ones that only look
	blocked   int      // so many calls get no answer
}

func newFakeAudio() *fakeAudio {
	return &fakeAudio{btIdx: "7", where: map[string]string{
		"20": "7", // the equalizer instance's own stream, on the Bluetooth sink
		"21": "7", // an app straight on the Bluetooth sink
		"22": "8", // a player on the equalizer instance
		"23": "0", // an alarm on the phone output: not touched
	}}
}

func (f *fakeAudio) sinks() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sink #0\n\tName: sink.deep_buffer\n\tOwner Module: 4\n")
	if !f.btGone || f.btIdx == "7" {
		fmt.Fprintf(&b, "Sink #%s\n\tName: bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink\n\tOwner Module: 30\n", f.btIdx)
	}
	fmt.Fprintf(&b, "Sink #8\n\tName: sink.sfeq_bt_AA_BB_CC_DD_EE_FF\n\tOwner Module: 31\n\tProperties:\n\t\tdevice.master_device = \"bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink\"\n")
	if f.standin {
		fmt.Fprintf(&b, "Sink #9\n\tName: %s\n\tOwner Module: %s\n", standinSink, f.standinOf)
	}
	return b.String()
}

func (f *fakeAudio) inputs() string {
	var b strings.Builder
	for _, id := range []string{"20", "21", "22", "23"} {
		if f.where[id] == "" {
			continue
		}
		corked := "no"
		if id == f.corked {
			corked = "yes"
		}
		mod, name := "3", "app"
		if id == "20" {
			mod, name = "31", "sfeq-equalizer"
		}
		fmt.Fprintf(&b, "Sink Input #%s\n\tOwner Module: %s\n\tSink: %s\n\tCorked: %s\n\tProperties:\n\t\tmedia.name = \"%s\"\n", id, mod, f.where[id], corked, name)
	}
	return b.String()
}

func (f *fakeAudio) pactl(args ...string) (string, error) {
	cmd := strings.Join(args, " ")
	f.cmds = append(f.cmds, cmd)
	if f.blocked > 0 {
		f.blocked--
		return "", errors.New("signal: killed")
	}
	switch {
	case cmd == "list sinks":
		return f.sinks(), nil
	case cmd == "list sink-inputs":
		return f.inputs(), nil
	case cmd == "info":
		return "Default Sink: sink.null\n", nil // as on the Jolla Phone
	case strings.HasPrefix(cmd, "load-module module-null-sink"):
		f.log = append(f.log, "load standin")
		f.standin, f.standinOf = true, "42"
		return "42\n", nil
	case cmd == "unload-module 42":
		f.log = append(f.log, "unload standin")
		f.standin = false
		return "", nil
	case args[0] == "move-sink-input":
		f.log = append(f.log, "move "+args[1]+" "+args[2])
		idx := map[string]string{standinSink: "9", "sink.deep_buffer": "0", "bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink": f.btIdx}[args[2]]
		if idx == "" {
			return "", errors.New("no such sink " + args[2])
		}
		f.where[args[1]] = idx
		return "", nil
	}
	return "", errors.New("unexpected pactl " + cmd)
}

type fakePlayers struct {
	playing []string
	log     []string
}

func (p *fakePlayers) ops(f *fakeAudio) parkOps {
	return parkOps{
		pactl:   f.pactl,
		playing: func() []string { return p.playing },
		pause:   func(n string) error { p.log = append(p.log, "pause "+n); return nil },
		sleep:   func(time.Duration) {},
		timeout: 100 * time.Millisecond,
		phone:   func() string { return "sink.deep_buffer" },
	}
}

func TestKeepPlayingParksAndReturnsStreams(t *testing.T) {
	f := newFakeAudio()
	pl := &fakePlayers{playing: []string{"org.mpris.MediaPlayer2.jolla-mediaplayer"}}
	err := keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error {
		f.log = append(f.log, "switch")
		f.btIdx = "17" // the sink is recreated
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"load standin",
		"move 20 " + standinSink, "move 21 " + standinSink,
		"switch",
		"move 20 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink", "move 21 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink",
	}
	if !slices.Equal(f.log, want) {
		t.Errorf("sequence\n got %v\nwant %v", f.log, want)
	}
	if f.where["22"] != "8" || f.where["23"] != "0" {
		t.Errorf("streams that are not on the Bluetooth sink must stay: %v", f.where)
	}
	if len(pl.log) != 0 {
		t.Errorf("a pause is told to the headphones too, in the middle of their switch: leave the players alone, got %v", pl.log)
	}
}

func TestKeepPlayingSinkNeverBack(t *testing.T) {
	f := newFakeAudio()
	f.btGone = true
	pl := &fakePlayers{playing: []string{"org.mpris.MediaPlayer2.a"}}
	_ = keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error {
		f.btIdx = "17"
		return nil
	})
	if f.where["20"] != "0" || f.where["21"] != "0" {
		t.Errorf("nothing may stay parked: streams must go to the phone output, never to a null default sink, got %v", f.where)
	}
	if !slices.Equal(pl.log, []string{"pause org.mpris.MediaPlayer2.a"}) {
		t.Errorf("the headphones are gone: the player is paused and must not play on from the speaker: %v", pl.log)
	}
}

func TestKeepPlayingSwitchFails(t *testing.T) {
	f := newFakeAudio()
	pl := &fakePlayers{playing: []string{"org.mpris.MediaPlayer2.a"}}
	err := keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error { return errors.New("refused") })
	if err == nil || err.Error() != "refused" {
		t.Fatalf("the switch error must come back, got %v", err)
	}
	// the old sink still exists: the streams go back to it
	if f.where["20"] != "7" || f.where["21"] != "7" {
		t.Errorf("after a refused switch everything must be as before: %v", f.where)
	}
	if len(pl.log) != 0 {
		t.Errorf("the players go on as they were: %v", pl.log)
	}
}

func TestKeepPlayingNothingOnTheSink(t *testing.T) {
	f := newFakeAudio()
	f.where = map[string]string{"23": "0"}
	pl := &fakePlayers{}
	switched := false
	if err := keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error { switched = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if !switched || slices.Contains(f.log, "load standin") {
		t.Errorf("no stream on the sink: switch without a stand-in; log %v", f.log)
	}
}

// PulseAudio suspends a sink one second after nothing plays on it any more,
// and starts counting when the switch creates the new sink.
func TestKeepPlayingFillsTheNewSinkAtOnce(t *testing.T) {
	f := newFakeAudio()
	f.corked = "20"
	pl := &fakePlayers{}
	_ = keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error {
		f.btIdx, f.cmds = "17", nil
		return nil
	})
	want := []string{"list sinks", "move-sink-input 21 bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink"}
	if len(f.cmds) < 2 || !slices.Equal(f.cmds[:2], want) {
		t.Errorf("the stream that plays goes first, without another look: %v", f.cmds)
	}
	if f.where["20"] != "17" {
		t.Error("the paused stream must follow")
	}
}

// A device that hangs blocks PulseAudio for more than 20 seconds: every
// call is cut off, the switch too.
func TestKeepPlayingWaitsForABlockedSoundService(t *testing.T) {
	cut := errors.New("signal: killed")
	for _, c := range []struct {
		name string
		gone bool // the sink does not come back
		err  error
		want string
	}{
		{"cut off, and the sink is gone after that", true, cut, "0"},
		{"cut off, but the switch came through", false, cut, "17"},
		{"it blocks after the switch", true, nil, "0"},
	} {
		f := newFakeAudio()
		pl := &fakePlayers{}
		_ = keepPlaying(pl.ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error {
			f.blocked, f.btIdx, f.btGone = 6, "17", c.gone
			return c.err
		})
		if f.where["20"] != c.want || f.where["21"] != c.want {
			t.Errorf("%s: no stream may stay on the stand-in: %v", c.name, f.where)
		}
	}
}

// Without the equalizer the player sits on the Bluetooth sink itself.
func TestKeepPlayingWithoutTheEqualizer(t *testing.T) {
	f := newFakeAudio()
	f.where = map[string]string{"21": "7"}
	_ = keepPlaying((&fakePlayers{}).ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btIdx, f.cmds = "17", nil; return nil })
	if len(f.cmds) < 2 || !strings.HasPrefix(f.cmds[1], "move-sink-input 21 bluez_sink.") {
		t.Errorf("the player goes straight to the new sink: %v", f.cmds)
	}
}

// The service was killed in the middle of a switch.
func TestClearStandin(t *testing.T) {
	f := newFakeAudio()
	f.standin, f.standinOf = true, "42"
	f.where["20"], f.where["21"] = "9", "9"
	clearStandin((&fakePlayers{}).ops(f), false)
	if f.where["20"] != "7" || f.where["21"] != "7" {
		t.Errorf("back to the headphones: %v", f.where)
	}
	if !f.standin {
		t.Error("the stand-in stays for the next switch")
	}
	f.btGone, f.btIdx, f.where["21"] = true, "17", "9"
	clearStandin((&fakePlayers{}).ops(f), false)
	if f.where["21"] != "0" {
		t.Errorf("no headphones: to the phone, %v", f.where)
	}
	f.log = nil
	clearStandin((&fakePlayers{}).ops(f), false)
	if len(f.log) != 0 {
		t.Errorf("nothing left behind: nothing to do, %v", f.log)
	}
	clearStandin((&fakePlayers{}).ops(f), true)
	if f.standin {
		t.Error("the package goes: so does the stand-in")
	}
}

// Every sink that comes or goes uses up a little of what the sound service
// may ask on the system bus in one run (soundrun.go).
func TestStandinIsLoadedOnce(t *testing.T) {
	f := newFakeAudio()
	for _, idx := range []string{"17", "27"} {
		if err := keepPlaying((&fakePlayers{}).ops(f), "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.btIdx = idx; return nil }); err != nil {
			t.Fatal(err)
		}
		if f.where["20"] != idx || f.where["21"] != idx {
			t.Errorf("switch to %s: %v", idx, f.where)
		}
	}
	if n := strings.Count(strings.Join(f.log, "\n"), "load standin"); n != 1 || !f.standin {
		t.Errorf("loaded or unloaded %d times: %v", n, f.log)
	}
}

// The routing waits for a switch: a device or a sound service that hangs must
// not hold it for long.
func TestASwitchHasAnEnd(t *testing.T) {
	sweepAgain.Store(false)
	defer sweepAgain.Store(false)
	f := newFakeAudio()
	now, slept := time.Now(), time.Duration(0)
	o := (&fakePlayers{}).ops(f)
	o.sleep = func(d time.Duration) { slept += d; time.Sleep(time.Millisecond) }
	_ = keepPlaying(o, "bluez_card.AA_BB_CC_DD_EE_FF", func() error { f.blocked = 1 << 30; return errors.New("signal: killed") })
	if d := time.Since(now); d > 2*time.Second || !sweepAgain.Load() {
		t.Errorf("%v, looks again: %v", d, sweepAgain.Load())
	}
	if parkFor > 10*time.Second || parkLook < 200*time.Millisecond {
		t.Error("too long, or too often")
	}
}
