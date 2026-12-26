package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sfeq/internal/eqroute"
)

// phoneSound is a small sound service: sinks, streams, and the moves asked for.
type phoneSound struct {
	sinks, inputs string
	moves, loads  []string
	asked         int // for the rule
}

func sinkText(idx int, name, module, props string) string {
	s := fmt.Sprintf("Sink #%d\n\tState: IDLE\n\tName: %s\n\tDriver: x\n\tOwner Module: %s\n\tProperties:\n", idx, name, module)
	for _, p := range strings.Fields(props) {
		k, v, _ := strings.Cut(p, "=")
		s += fmt.Sprintf("\t\t%s = %q\n", k, v)
	}
	return s
}

func streamText(id, sink int, module, name, group string) string {
	s := fmt.Sprintf("Sink Input #%d\n", id)
	if module != "" {
		s += "\tOwner Module: " + module + "\n"
	}
	return s + fmt.Sprintf("\tSink: %d\n\tCorked: no\n\tProperties:\n\t\tmedia.name = %q\n\t\tpolicy.group = %q\n", sink, name, group)
}

const (
	sinkOut   = "droid.output.media=true"
	sinkEq    = "device.master_device=sink.out sfeq.route=true"
	sinkPlain = "device.master_device=sink.out sfeq.route=true"
)

// atStart is the sound service after its start with the package's file; rule:
// it has read the rule.
func atStart(rule bool) *phoneSound {
	group := "internal"
	if rule {
		group = eqroute.Group
	}
	remap := func(id, sink int, module string) string {
		s := streamText(id, sink, module, "Remapped Stream", group)
		return s + "\t\tmedia.role = \"filter\"\n"
	}
	return &phoneSound{
		sinks: sinkText(1, "sink.out", "2", sinkOut) + sinkText(3, "sink.sfeq", "5", sinkEq) +
			sinkText(4, "sink.sfeq_plain", "6", sinkPlain) + sinkText(5, "sink.sfeq_last", "7", sinkPlain),
		inputs: streamText(1, 1, "5", eqStreamName, "internal") + remap(2, 1, "6") + remap(3, 3, "7"),
	}
}

func (p *phoneSound) use(t *testing.T) {
	t.Helper()
	f := func(args ...string) (string, error) {
		switch {
		case args[0] == "list" && args[1] == "sinks":
			return p.sinks, nil
		case args[0] == "list" && args[1] == "sink-inputs":
			return p.inputs, nil
		case args[0] == "move-sink-input":
			p.moves = append(p.moves, args[1]+">"+args[2])
		case args[0] == "load-module":
			p.loads = append(p.loads, strings.Join(args[1:], " "))
		}
		return "", nil
	}
	fakePactl.Store(&f)
	oldMaster, oldAsk := master(), askRouteSoon
	askRouteSoon = func() { p.asked++ }
	setMaster("sink.out")
	looks.reset(time.Now)
	routeMu.Lock()
	gate = routeGate{}
	tracker.reset()
	clear(pausedEq)
	routeMu.Unlock()
	mu.Lock()
	was := cur.Enabled
	mu.Unlock()
	t.Cleanup(func() {
		fakePactl.Store(nil)
		askRouteSoon = oldAsk
		setMaster(oldMaster)
		setEnabled(was)
		setCompat(false, "")
		looks.reset(time.Now)
		routeMu.Lock()
		gate = routeGate{}
		tracker.reset()
		clear(pausedEq)
		routeMu.Unlock()
	})
}

func setEnabled(on bool) { mu.Lock(); cur.Enabled = on; mu.Unlock() }

func (p *phoneSound) want(t *testing.T, what string, moves ...string) {
	t.Helper()
	if !slices.Equal(p.moves, moves) {
		t.Errorf("%s: moves %v, want %v", what, p.moves, moves)
	}
	p.moves = nil
}

func TestPlacedOnNeedsTheRuleInUse(t *testing.T) {
	for _, c := range []struct {
		name string
		p    *phoneSound
		want string
	}{
		{"rule read", atStart(true), "sink.sfeq"},
		{"outputs there, rule not read", atStart(false), ""},
		{"no equalizer at the start, one loaded later", func() *phoneSound {
			p := atStart(true)
			p.sinks = strings.Replace(p.sinks, sinkText(3, "sink.sfeq", "5", sinkEq), sinkText(3, "sink.sfeq", "5", "device.master_device=sink.out"), 1)
			return p
		}(), ""},
	} {
		if got := placedOn(parseSinks(c.p.sinks), parseInputs(c.p.inputs)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMusicThatStartsOnTheEqualizerIsNotMoved(t *testing.T) {
	p := atStart(true)
	p.use(t)
	setEnabled(true)
	p.inputs += streamText(10, 3, "", "song", "player")
	route()
	p.want(t, "on")
	setEnabled(false)
	looks.reset(time.Now)
	route()
	p.want(t, "turned off: the plugin passes it on")
	releaseStreams()
	p.want(t, "the service ends")
	setEnabled(true)
	looks.reset(time.Now)
	route()
	p.want(t, "on again")
	// a route the rule leaves alone (an app call) is still served by moving
	p.inputs += streamText(11, 1, "", "song", "player")
	looks.reset(time.Now)
	route()
	p.want(t, "on the phone's output", "11>sink.sfeq")
}

func TestWithoutTheRuleMusicIsMovedAsBefore(t *testing.T) {
	p := atStart(false)
	p.use(t)
	setEnabled(true)
	p.inputs += streamText(10, 1, "", "song", "player")
	route()
	p.want(t, "on", "10>sink.sfeq")
	p.inputs = strings.Replace(p.inputs, streamText(10, 1, "", "song", "player"), streamText(10, 3, "", "song", "player"), 1)
	setEnabled(false)
	looks.reset(time.Now)
	route()
	p.want(t, "off", "10>sink.out")
}

func TestTheVoiceOfAnAppCallLeavesTheEqualizer(t *testing.T) {
	p := atStart(true)
	p.use(t)
	p.inputs += streamText(10, 3, "", "voice", "aliencall") + streamText(11, 3, "", "song", "player")
	setEnabled(false)
	route()
	p.want(t, "off", "10>sink.out")
	setEnabled(true)
	looks.reset(time.Now)
	route()
	p.want(t, "on", "10>sink.out")
}

func TestMusicLeavesAnEqualizerThatCannotBeUsed(t *testing.T) {
	for _, on := range []bool{true, false} {
		// its own stream is not left alone by the policy
		p := atStart(true)
		p.inputs = strings.Replace(p.inputs, streamText(1, 1, "5", eqStreamName, "internal"), streamText(1, 1, "5", eqStreamName, "othermedia"), 1)
		p.inputs += streamText(10, 3, "", "song", "player")
		p.use(t)
		setEnabled(on)
		route()
		if len(p.moves) == 0 || p.moves[0] != "10>sink.out" {
			t.Errorf("on %v, other group: moves %v", on, p.moves)
		}
		if on && p.asked != 1 { // to take the rule away
			t.Errorf("compatibility mode: asked %d times", p.asked)
		}
		setCompat(false, "")
		// it stalled
		p = atStart(true)
		p.inputs += streamText(10, 3, "", "song", "player")
		p.use(t)
		setEnabled(on)
		route()
		routeMu.Lock()
		pausedEq["sink.sfeq"] = true
		routeMu.Unlock()
		looks.reset(time.Now)
		route()
		p.want(t, fmt.Sprintf("on %v, stalled", on), "10>sink.out")
	}
}

func TestMusicOnThePlainOutputGoesToAnEqualizerLoadedLater(t *testing.T) {
	p := atStart(true)
	p.sinks = strings.Replace(p.sinks, sinkText(3, "sink.sfeq", "5", sinkEq), sinkText(3, "sink.sfeq", "5", "device.master_device=sink.out"), 1)
	p.inputs += streamText(10, 4, "", "song", "player")
	p.use(t)
	setEnabled(true)
	route()
	p.want(t, "on", "10>sink.sfeq")
}

func TestPassThrough(t *testing.T) {
	old := bandsPath
	bandsPath = filepath.Join(t.TempDir(), "bands")
	defer func() { bandsPath = old }()
	for _, rule := range []bool{true, false} {
		p := atStart(rule)
		p.use(t)
		setEnabled(true)
		passThrough()
		b, err := os.ReadFile(bandsPath)
		if !rule {
			if err == nil {
				t.Error("written without the rule in use")
			}
			continue
		}
		bandsMu.Unlock() // held for good there
		os.Remove(bandsPath)
		if err != nil || len(b) != 4*19 {
			t.Fatalf("%v, %d bytes", err, len(b))
		}
		if v := math.Float32frombits(binary.LittleEndian.Uint32(b)); v != 0 {
			t.Errorf("still on: %v", v)
		}
	}
}

func TestRouteWanted(t *testing.T) {
	good := func() routeState {
		p := atStart(false)
		return routeState{want: "rule", out: eqroute.Match{Prop: "droid.output.media", Method: "equals", Arg: "true"},
			sinks: p.sinks, ins: parseInputs(p.inputs), startsOn: "sink.out"}
	}
	if !routeWanted(good()) {
		t.Fatal("a phone it is for")
	}
	for name, change := range map[string]func(*routeState){
		"no rule for this phone":            func(s *routeState) { s.want = "" },
		"it failed before":                  func(s *routeState) { s.failed = true },
		"compatibility mode":                func(s *routeState) { s.compat = true },
		"the speaker plays elsewhere":       func(s *routeState) { s.out.Prop = "droid.output.other" },
		"the equalizer starts elsewhere":    func(s *routeState) { s.startsOn = "sink.other" },
		"the equalizer plays elsewhere":     func(s *routeState) { s.sinks = strings.ReplaceAll(s.sinks, "sink.out\"", "sink.two\"") },
		"its stream is not left alone":      func(s *routeState) { s.ins[0].props["policy.group"] = "othermedia" },
		"another output comes first for it": func(s *routeState) { s.sinks = sinkText(0, "sink.first", "1", sinkOut) + s.sinks },
		"the phone's output is not there":   func(s *routeState) { s.out.Arg = "false" },
	} {
		s := good()
		change(&s)
		if routeWanted(s) {
			t.Errorf("%s: wants the rule", name)
		}
	}
}

func TestLiveLoadsNeverCarryTheProperty(t *testing.T) {
	base := fields(`module-ladspa-sink sink_name=sink.sfeq sink_master=sink.out plugin=/p label=sfeq sink_properties='device.description=Equalizer sfeq.route=true' sink_input_properties=media.name=x`)
	if len(base) != 7 {
		t.Fatalf("split wrong: %q", base)
	}
	for _, desc := range []string{"", "Equalizer_(Bluetooth)"} {
		if got := strings.Join(loadArgsFor(base, "sink.sfeq_r1", "sink.out", "/x", desc, 0, ownIdentity), " "); strings.Contains(got, eqroute.Property) || !strings.Contains(got, "device.description=Equalizer") {
			t.Errorf("got %s", got)
		}
	}
}

func TestMendRoute(t *testing.T) {
	d := t.TempDir()
	oldPaths, oldBad := routePaths, routeBad
	routePaths.File, routeBad = filepath.Join(d, "route.conf"), filepath.Join(d, "failed")
	defer func() { routePaths, routeBad = oldPaths, oldBad }()
	t.Setenv("PULSE_RUNTIME_PATH", d)
	if err := os.WriteFile(routePaths.File, []byte("rule"), 0644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.WriteFile(filepath.Join(d, "pid"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	pid := func(at time.Time) { _ = os.Chtimes(filepath.Join(d, "pid"), at, at) }

	p := atStart(true)
	p.use(t)
	pid(later)
	mendRoute()
	if len(p.loads) != 0 {
		t.Errorf("all is there: %v", p.loads)
	}
	p = &phoneSound{sinks: sinkText(1, "sink.out", "2", sinkOut)}
	p.use(t)
	pid(time.Now().Add(-time.Hour))
	mendRoute()
	if len(p.loads) != 0 {
		t.Errorf("the rule is newer than the sound service: %v", p.loads)
	}
	pid(later)
	mendRoute()
	if len(p.loads) != 1 || !strings.Contains(p.loads[0], "sfeq.route=true") || !strings.Contains(p.loads[0], "master=sink.out") {
		t.Errorf("no output for the rule: %v", p.loads)
	}
	if b, _ := os.ReadFile(routeBad); strings.TrimSpace(string(b)) != ruleSum("rule") {
		t.Errorf("not noted: %q", b)
	}
}

func TestAskRoute(t *testing.T) {
	d := t.TempDir()
	oldPaths, oldBad, oldAsk := routePaths, routeBad, hdAskDir
	defer func() { routePaths, routeBad, hdAskDir = oldPaths, oldBad, oldAsk }()
	routePaths = eqroute.Paths{File: filepath.Join(d, "route.conf")} // nothing of a phone is there
	routeBad, hdAskDir = filepath.Join(d, "failed"), filepath.Join(d, "ask")
	if err := os.Mkdir(hdAskDir, 0755); err != nil {
		t.Fatal(err)
	}
	atStart(true).use(t)
	askRoute()
	if l, _ := os.ReadDir(hdAskDir); len(l) != 0 {
		t.Error("nothing to ask for")
	}
	if err := os.WriteFile(routePaths.File, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool)
	go func() { // the helper
		for i := 0; i < 100; i++ {
			if os.Remove(filepath.Join(hdAskDir, eqroute.Off)) == nil {
				_ = os.Remove(routePaths.File)
				done <- true
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		done <- false
	}()
	askRoute()
	if !<-done {
		t.Error("a rule that is not for this phone stays")
	}
}
