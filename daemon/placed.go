package main

// Music that starts on the equalizer.
//
// A stream the service moves to the equalizer after it started keeps a
// smaller buffer for as long as it plays: the sound service works it out
// while the stream has no output. On phones that ask for much sound at once
// that is too little, and there is a hole when it moves. So where the phone's
// own policy files can be read, a rule makes the policy start music for the
// speaker and wired headphones on the main equalizer (internal/eqroute).
//
// The sound service reads the rule when it starts, never before; until then
// the service moves the music as it does without one. It never restarts the
// sound service for it. What tells that the rule is in use is the policy group
// of the plain outputs' own streams, which only the rule gives. Then:
//   - nothing on these outputs is moved, except away from an equalizer that
//     cannot be used, and the voice of an app call. The rule is for every
//     group the policy routes there, so besides music and games also tones of
//     the phone app and sounds without a group of their own go through it;
//   - "off" is the plugin passing the sound on unchanged. That also goes for
//     the end of the service and the removal of the package;
//   - a new plugin is used from the next start of the sound service.
// Bluetooth, calls and everything the rule leaves alone work as before.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sfeq/internal/eqroute"
)

// placedOn is the equalizer on which the running sound service itself starts
// music, "" for none.
func placedOn(sk []sinkInfo, ins []input) string {
	main, ok := findSink(sk, eqSink)
	if !ok || !main.route {
		return ""
	}
	if !routeInUse(sk, ins) {
		return ""
	}
	return main.name
}

// routeInUse: the running sound service has read the rule.
func routeInUse(sk []sinkInfo, ins []input) bool {
	for _, s := range sk {
		if s.route && s.module != "" && slices.ContainsFunc(ins, func(in input) bool {
			return in.module == s.module && in.props["policy.group"] == eqroute.Group
		}) {
			return true
		}
	}
	return false
}

// placedUnseen is that as far as it can be told without the streams: the sound
// service started after the rule was written, and our output for it is there.
func placedUnseen() bool {
	if !limited.Load() {
		return false
	}
	fi, err := os.Stat(routePaths.File)
	if err != nil {
		return false
	}
	start := soundServiceStart()
	if start.IsZero() || changedAt(fi).After(start) {
		return false
	}
	main, ok := findSink(parseSinks(looks.last("sinks")), eqSink)
	return ok && main.route
}

// startsRight: new music starts where it should, so there is nothing to do for
// it at once: on the equalizer, by the rule, with no Bluetooth music output
// that has an equalizer of its own. From memory only. routeMu is held.
func startsRight() bool {
	sinksOut, insOut, ok := looks.kept()
	if !ok || compat.Load() {
		return false
	}
	sk := parseSinks(sinksOut)
	if slices.ContainsFunc(sk, func(s sinkInfo) bool { return strings.HasPrefix(s.name, "bluez_sink.") }) {
		return false
	}
	ins := parseInputs(insOut)
	n := placedOn(sk, ins)
	return n != "" && !pausedEq[n]
}

// leavePlaced takes off that equalizer what must not play there: everything if
// its own stream is not left alone by the policy or it stalled, else the voice
// of an app call. Calls are never changed by the equalizer, and that voice can
// start there before the policy knows of the call. routeMu is held.
func leavePlaced(sk []sinkInfo, ins []input) {
	n := placedOn(sk, ins)
	if n == "" {
		return
	}
	eq, _ := findSink(sk, n)
	if name, _ := chooseEq([]sinkInfo{eq}, ins, pausedEq); name != "" && !compat.Load() {
		ins = slices.DeleteFunc(slices.Clone(ins), func(in input) bool { return in.props["policy.group"] != "aliencall" })
	}
	releaseFrom(sk, ins, []string{n})
}

// findStalled is for --release, which does not know what the service saw: like
// the watchdog it looks twice. An equalizer that stalled is not left with music
// on it.
func findStalled() {
	stalled := func() []string {
		sk, ins, ok := soundState()
		if !ok || placedOn(sk, ins) == "" {
			return nil
		}
		return stalledEqs(sk, ins)
	}
	first := stalled()
	if len(first) == 0 {
		return
	}
	stallWait()
	looks.stale("sinks")
	looks.stale("sink-inputs")
	for _, n := range stalled() {
		if slices.Contains(first, n) {
			pausedEq[n] = true
		}
	}
}

// passThrough makes the plugin pass the sound on unchanged, for the time
// without the service: nobody would follow a change from headphones to the
// speaker then. The settings are not changed; the service writes the file
// again when it starts. No other value is written after it.
func passThrough() {
	sk, ins, ok := soundState()
	if !(ok && placedOn(sk, ins) != "") && !placedUnseen() {
		return
	}
	bandsMu.Lock() // for good: the program ends
	mu.Lock()
	s, o := cur, outs
	mu.Unlock()
	s.Enabled = false
	vals := bandValues(s, o.phone)
	vals[17] = 0 // and not turned down for a call
	if err := writeValues(bandsPath, vals); err != nil {
		log.Printf("bands: %v", err)
	}
}

// ---------- asking for the rule ----------

// replaced in tests
var (
	routePaths = eqroute.Phone
	routeBad   = filepath.Join(dir, "route-failed")
	// not at once: the caller may hold routeMu, and the helper takes its time
	askRouteSoon = func() { go askRoute() }
	routeWant    = func() (string, eqroute.Match, error) { return routePaths.Want() }
	startArgs    = loadArgs
	policyRead   = policyRuleLoaded
	// the root helper answers: the user may have switched it off
	helperOn = func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "sfeq-bt-forget.path").Run() == nil
	}
	stallWait = func() { time.Sleep(stallConfirm) }
)

// routeState is what the decision goes by.
type routeState struct {
	want     string // the rule for this phone, "": none
	out      eqroute.Match
	sinks    string // pactl list sinks
	ins      []input
	startsOn string // the output the equalizer gets at the start of the sound service
	failed   bool   // this rule did not work here before
	compat   bool   // compatibility mode (policy.go)
	modules  string // pactl list modules
}

var reModuleHead = regexp.MustCompile(`(?m)^Module #(\d+)\n\s+Name: (\S+)`)

// startFileWorks: the running sound service loaded one of our outputs from the
// start file, before the policy. So at that point of the start there is an
// output of the phone, which the plain ones need, and they will be there at the
// next start too. The numbers of the modules go up.
func startFileWorks(modules string, sk []sinkInfo) bool {
	policy := -1
	for _, m := range reModuleHead.FindAllStringSubmatch(modules, -1) {
		if m[2] == "module-policy-enforcement" {
			policy, _ = strconv.Atoi(m[1])
			break
		}
	}
	return slices.ContainsFunc(sk, func(s sinkInfo) bool {
		n, err := strconv.Atoi(s.module)
		return err == nil && n < policy && (s.route || isMainEq(s.name))
	})
}

// routeWanted: the rule is right for this phone. The equalizer must play on
// the output that the phone's rules use for the speaker, now and after the
// next start, its own stream must be left alone, and our start file must have
// worked on this phone.
func routeWanted(st routeState) bool {
	return startFileWorks(st.modules, parseSinks(st.sinks)) && routeFits(st, true)
}

// routeFits is that without the start file; and without the equalizer, when it
// is not loaded yet.
func routeFits(st routeState, loaded bool) bool {
	if st.want == "" || st.failed || st.compat {
		return false
	}
	sk := parseSinks(st.sinks)
	out := ""
	for _, s := range sinkProps(st.sinks) {
		if st.out.Fits(s.name, s.props) {
			out = s.name // the policy takes the first too
			break
		}
	}
	if out == "" || out != st.startsOn {
		return false
	}
	mains := mainEqs(sk)
	if !loaded && len(mains) == 0 {
		return true
	}
	mains = slices.DeleteFunc(mains, func(s sinkInfo) bool { return s.master != out })
	name, bad := chooseEq(mains, st.ins, nil)
	return name != "" && bad == ""
}

type namedProps struct {
	name  string
	props map[string]string
}

// sinkProps reads the names and properties from `pactl list sinks`.
func sinkProps(out string) []namedProps {
	var res []namedProps
	for _, l := range strings.Split(out, "\n") {
		if reSinkHead.MatchString(l) {
			res = append(res, namedProps{props: map[string]string{}})
			continue
		}
		if len(res) == 0 {
			continue
		}
		c := &res[len(res)-1]
		if n, ok := strings.CutPrefix(strings.TrimSpace(l), "Name: "); ok && c.name == "" {
			c.name = n
		} else if m := reProp.FindStringSubmatch(l); m != nil {
			c.props[m[1]] = m[2]
		}
	}
	return res
}

func argOf(args []string, key string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, key+"="); ok {
			return v
		}
	}
	return ""
}

func ruleSum(rule string) string {
	h := sha256.Sum256([]byte(rule))
	return hex.EncodeToString(h[:])
}

var (
	routeAsk   sync.Mutex
	routeAgain atomic.Bool // no answer: the regular look asks again
)

// askRoute has the root helper write the rule, or take it away, for the next
// start of the sound service.
func askRoute() {
	routeAsk.Lock()
	defer routeAsk.Unlock()
	routeAgain.Store(false)
	out, err := looks.list("sinks")
	if err != nil {
		routeAgain.Store(true)
		return
	}
	// Without the streams it goes by the files: the rule itself keeps the
	// equalizer's own stream "internal", like the policy rule before it
	insOut, err := looks.list("sink-inputs")
	unseen := limited.Load() && errors.Is(err, errNoGuard)
	if err != nil && !unseen {
		routeAgain.Store(true)
		return
	}
	mods, err := looks.list("modules")
	if err != nil {
		routeAgain.Store(true)
		return
	}
	was, _ := os.ReadFile(routeBad)
	failed := func(rule string) bool { return strings.TrimSpace(string(was)) == ruleSum(rule) }
	have, err := os.ReadFile(routePaths.File)
	there := err == nil
	want, m, err := routeWant()
	st := routeState{want: want, out: m, sinks: out, ins: parseInputs(insOut), startsOn: argOf(startArgs(), "sink_master"),
		failed: want != "" && failed(want), compat: compat.Load(), modules: mods}
	sk := parseSinks(out)
	ruleLater.Store(!startFileWorks(mods, sk) && routeFits(st, false) && helperOn())
	if unseen && !policyRead() {
		return
	}
	if len(mainEqs(sk)) == 0 && !(there && failed(string(have))) {
		return // nothing is known yet
	}
	if err != nil {
		log.Printf("no rule for where music starts: %v", err)
	}
	switch {
	case routeWanted(st):
		if there && string(have) == want {
			return
		}
		right := func() bool { b, err := os.ReadFile(routePaths.File); return err == nil && string(b) == want }
		if !askHelper(eqroute.On, right) {
			log.Printf("where music starts: the helper does not answer")
			return
		}
		log.Printf("music starts on the equalizer from the next start of the sound service")
	case there:
		gone := func() bool { _, err := os.Stat(routePaths.File); return os.IsNotExist(err) }
		if !askHelper(eqroute.Off, gone) {
			log.Printf("where music starts: the helper does not answer")
			return
		}
		log.Printf("the rule for where music starts is taken away")
	}
}

// mendRoute: the rule was there when the sound service started, but none of
// the outputs it is for. That must not happen (internal/eqroute), and music
// would have no output. One is loaded at once, and the rule is not used again.
func mendRoute() {
	fi, err := os.Stat(routePaths.File)
	if err != nil {
		return
	}
	start := soundServiceStart()
	if start.IsZero() || changedAt(fi).After(start) {
		return
	}
	out, err := looks.list("sinks")
	if err != nil {
		return
	}
	sk := parseSinks(out)
	if slices.ContainsFunc(sk, func(s sinkInfo) bool { return s.route }) {
		return
	}
	log.Printf("the outputs music starts on are missing: loading one")
	args := []string{"load-module", "module-remap-sink", "sink_name=" + eqroute.LastSink,
		"sink_properties='device.description=Plain " + eqroute.Property + "=true'"}
	if m := phoneOutput(); m != "" {
		args = append(args, "master="+m)
	}
	if _, err := pactl(args...); err != nil {
		log.Printf("load %s: %v", eqroute.LastSink, err)
	}
	b, err := os.ReadFile(routePaths.File)
	if err == nil {
		err = os.WriteFile(routeBad, []byte(ruleSum(string(b))+"\n"), 0644)
	}
	if err != nil {
		log.Printf("where music starts: %v", err)
	}
}
