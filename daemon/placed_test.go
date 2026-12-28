package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sfeq/internal/eqroute"
)

// phoneSound is a small sound service: sinks, streams, and the moves asked for.
type phoneSound struct {
	sinks, inputs string
	moves, loads  []string
	asked         int // for the rule
	modules       string
	noInputs      bool // the sound service does not say
}

func moduleText(idx int, name string) string {
	return fmt.Sprintf("Module #%d\n\tName: %s\n\tArgument: \n", idx, name)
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
		modules: moduleText(2, "module-x") + moduleText(5, "module-ladspa-sink") + moduleText(9, "module-policy-enforcement"),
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
			if p.noInputs {
				return "", errors.New("busy")
			}
			return p.inputs, nil
		case args[0] == "list" && args[1] == "modules":
			return p.modules, nil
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
		endBeside()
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
			sinks: p.sinks, ins: parseInputs(p.inputs), startsOn: "sink.out", modules: p.modules}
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
		"the start file does not work here": func(s *routeState) { s.modules = moduleText(4, "module-policy-enforcement") },
		"no policy":                         func(s *routeState) { s.modules = "" },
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

// helper answers one request as the root helper does.
func helper(name string, do func()) chan bool {
	done := make(chan bool, 1)
	go func() {
		for i := 0; i < 100; i++ {
			if os.Remove(filepath.Join(hdAskDir, name)) == nil {
				do()
				done <- true
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		done <- false
	}()
	return done
}

func TestAskRouteWritesOnce(t *testing.T) {
	d := t.TempDir()
	oldPaths, oldBad, oldAsk, oldWant, oldArgs := routePaths, routeBad, hdAskDir, routeWant, startArgs
	defer func() {
		routePaths, routeBad, hdAskDir, routeWant, startArgs = oldPaths, oldBad, oldAsk, oldWant, oldArgs
	}()
	routePaths = eqroute.Paths{File: filepath.Join(d, "route.conf")}
	routeBad, hdAskDir = filepath.Join(d, "failed"), filepath.Join(d, "ask")
	routeWant = func() (string, eqroute.Match, error) {
		return "rule", eqroute.Match{Prop: "droid.output.media", Method: "equals", Arg: "true"}, nil
	}
	startArgs = func() []string { return []string{"module-ladspa-sink", "sink_master=sink.out"} }
	if err := os.Mkdir(hdAskDir, 0755); err != nil {
		t.Fatal(err)
	}
	p := atStart(false)
	p.use(t)
	write := func() { _ = os.WriteFile(routePaths.File, []byte("rule"), 0644) }
	done := helper(eqroute.On, write)
	askRoute()
	if !<-done {
		t.Fatal("not asked for")
	}
	askRoute()
	if l, _ := os.ReadDir(hdAskDir); len(l) != 0 {
		t.Errorf("asked again for the same rule: %v", l)
	}
	// it failed at a start: taken away, also when there is no equalizer
	if err := os.WriteFile(routeBad, []byte(ruleSum("rule")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	p.sinks = sinkText(1, "sink.out", "2", sinkOut)
	looks.reset(time.Now)
	done = helper(eqroute.Off, func() { _ = os.Remove(routePaths.File) })
	askRoute()
	if !<-done {
		t.Error("a rule that failed stays")
	}
}

func TestWatchdogWithTheEqualizerOff(t *testing.T) {
	for _, rule := range []bool{true, false} {
		p := atStart(rule)
		p.inputs = strings.Replace(p.inputs, "Corked: no", "Corked: yes", 1) + streamText(10, 3, "", "song", "player")
		p.use(t)
		start := time.Now()
		var later atomic.Int64 // a timer of an earlier test may still ask for the time
		looks.reset(func() time.Time { return start.Add(time.Duration(later.Load())) })
		setEnabled(false)
		watchdog()
		p.want(t, "seen once")
		later.Store(int64(stallConfirm + time.Second))
		watchdog()
		if rule {
			p.want(t, "seen again", "10>sink.out")
		} else {
			p.want(t, "nothing plays there by the policy")
		}
	}
}

// What a test started beside ends with it. It would ask pactl itself in the next
// one, and who looks there meanwhile gets no answer.
func TestNothingRunsOnAfterATest(t *testing.T) {
	was := execPactl
	defer func() { execPactl = was }()
	var asked atomic.Int64
	execPactl = func(time.Duration, ...string) (string, error) {
		asked.Add(1)
		return "", errors.New("no sound service")
	}
	t.Run("stalled", func(t *testing.T) {
		p := atStart(true)
		p.inputs = strings.Replace(p.inputs, "Corked: no", "Corked: yes", 1) + streamText(10, 3, "", "song", "player")
		p.use(t)
		var later atomic.Int64
		start := time.Now()
		looks.reset(func() time.Time { return start.Add(time.Duration(later.Load())) })
		outMu.Lock() // the look at the output is not done when the test is
		t.Cleanup(func() { time.AfterFunc(50*time.Millisecond, outMu.Unlock) })
		watchdog()
		later.Store(int64(stallConfirm + time.Second))
		watchdog()
		p.want(t, "seen twice", "10>sink.out")
	})
	time.Sleep(100 * time.Millisecond)
	outMu.Lock()
	defer outMu.Unlock()
	if n := asked.Load(); n != 0 {
		t.Errorf("pactl was asked %d times", n)
	}
}

// --release is a program of its own and knows nothing the service saw.
func TestReleaseTakesMusicOffAStalledEqualizer(t *testing.T) {
	was := stallWait
	stallWait = func() {}
	defer func() { stallWait = was }()
	for _, stalled := range []bool{true, false} {
		p := atStart(true)
		if stalled {
			p.inputs = strings.Replace(p.inputs, "Corked: no", "Corked: yes", 1)
		}
		p.inputs += streamText(10, 3, "", "song", "player")
		p.use(t)
		findStalled()
		releaseStreams()
		if stalled {
			p.want(t, "stalled", "10>sink.out")
		} else {
			p.want(t, "it plays")
		}
	}
}

func TestNoSecondEqualizerBesideTheOneMusicStartsOn(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PULSE_RUNTIME_PATH", d)
	oldArgs := startArgs
	oldRev, oldTry := pluginRev, lastLoadTry
	defer func() { startArgs, pluginRev, lastLoadTry = oldArgs, oldRev, oldTry; oldPlugin.Store(false) }()
	pluginRev, lastLoadTry = "00000001", time.Time{}
	startArgs = func() []string { return []string{"module-ladspa-sink", "sink_master=sink.out"} }
	p := atStart(true) // its plugin has no revision: an older one
	p.use(t)
	ensureSink()
	if len(p.loads) != 0 || !oldPlugin.Load() {
		t.Errorf("loads %v, told %v", p.loads, oldPlugin.Load())
	}
	oldPlugin.Store(false)
	lastLoadTry = time.Time{}
	p.noInputs = true
	looks.reset(time.Now)
	ensureSink()
	if len(p.loads) != 0 || !lastLoadTry.IsZero() {
		t.Errorf("the sound service did not say: loads %v", p.loads)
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
