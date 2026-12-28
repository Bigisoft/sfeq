package main

// Taking an update, or a fresh install, into use without restarting the
// phone or the sound service.
//
// The sound service cannot swap a loaded plugin: opening the same path
// again returns the copy it has, and unloading an equalizer sink live
// aborts it. So every plugin is also installed under a name with its
// revision (sfeq-<revision>.so) and reports that revision in its LADSPA
// name, which module-ladspa-sink puts on the sink (device.ladspa.name).
// That tells for sure what is loaded. When it is not the installed one, the
// new plugin is loaded beside it as a second sink, the streams move over and
// the old sink stays idle until the sound service next starts. A failure
// leaves the old one in use, and State says so (oldPlugin).
//
// An equalizer may only be loaded when its own stream lands in the policy
// group "internal". The policy module reads its rules only when the sound
// service starts, so after a fresh install our own rule is not known. Many
// phones ship a rule of their own that gives that group; those are read from
// the policy files, and a short silent test stream asks the running sound
// service what it really does with each. Without one that works nothing is
// loaded, and the app asks for one restart.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// pluginRev is the revision of the plugin in the same package, set by the
// build (-X main.pluginRev=...); "" in a plain go build.
var pluginRev = ""

const (
	eqLivePrefix = eqSink + "_r"
	eqMark       = "sfeq.equalizer" // property of the streams of our own equalizers
)

// oldPlugin: the installed plugin could not be loaded, the version before
// it is still in use.
var oldPlugin atomic.Bool

func isMainEq(n string) bool { return n == eqSink || strings.HasPrefix(n, eqLivePrefix) }

// isCurrent: the sink runs the installed plugin.
func isCurrent(s sinkInfo) bool { return pluginRev == "" || s.rev == pluginRev }

func mainEqs(sk []sinkInfo) []sinkInfo {
	var res []sinkInfo
	for _, s := range sk {
		if isMainEq(s.name) {
			res = append(res, s)
		}
	}
	return res
}

func anyCurrent(cands []sinkInfo) bool {
	for _, s := range cands {
		if isCurrent(s) {
			return true
		}
	}
	return false
}

var reBtRev = regexp.MustCompile(`_r[0-9a-f]+$`)

// btEqBase is the name of a Bluetooth equalizer without its revision.
func btEqBase(n string) string { return reBtRev.ReplaceAllString(n, "") }

func btEqs(sk []sinkInfo, base string) []sinkInfo {
	var res []sinkInfo
	for _, s := range sk {
		if strings.HasPrefix(s.name, btPrefix) && btEqBase(s.name) == base {
			res = append(res, s)
		}
	}
	return res
}

// liveName is the name to load an equalizer under now: base, or base with
// the revision while an older one holds that name; "" when both are taken.
func liveName(base string, sk []sinkInfo) string {
	if _, ok := findSink(sk, base); !ok {
		return base
	}
	n := base + "_r" + pluginRev
	if _, ok := findSink(sk, n); ok || pluginRev == "" {
		return ""
	}
	return n
}

// chooseEq picks among equalizers for the same output: one whose own
// stream really is in the policy group "internal" and that is not left out
// (skip, after a stall), the installed plugin before an older one. When the
// group is what rules them all out it is returned as bad.
func chooseEq(cands []sinkInfo, ins []input, skip map[string]bool) (name, bad string) {
	current := false
	for _, s := range cands {
		if skip[s.name] {
			continue
		}
		group := "internal" // no stream seen: nothing is known, no problem
		for _, in := range ins {
			if in.module == s.module && isEqStream(in) {
				if group = in.props["policy.group"]; group == "" {
					group = "none"
				}
			}
		}
		if group != "internal" {
			bad = group
			continue
		}
		if name == "" || isCurrent(s) && !current {
			name, current = s.name, isCurrent(s)
		}
	}
	if name != "" {
		bad = ""
	}
	return name, bad
}

// ---------- which policy rule makes a stream "internal" ----------

type prop struct{ k, v string }

// identity is the set of properties an equalizer's own stream gets, so that
// a policy rule matches it.
type identity []prop

var ownIdentity = identity{{"media.name", eqStreamName}, {eqMark, "1"}}

func (id identity) get(k string) string {
	for _, p := range id {
		if p.k == k {
			return p.v
		}
	}
	return ""
}

func (id identity) moduleArg() string {
	var f []string
	for _, p := range id {
		f = append(f, p.k+`="`+p.v+`"`)
	}
	return "sink_input_properties='" + strings.Join(f, " ") + "'"
}

var (
	reRuleProp = regexp.MustCompile(`^property\s*=\s*([A-Za-z0-9._-]+)@(equals|startswith):"([^"'\\$]+)"\s*(?:#.*)?$`)
	reRuleLine = regexp.MustCompile(`^([a-z_-]+)\s*=\s*([^#]*)`)
)

// internalRules returns an identity for every [stream] rule in a policy
// file that puts streams in the group "internal" by a property alone.
func internalRules(text string) []identity {
	var res []identity
	var id identity
	in, usable, internal := false, true, false
	end := func() {
		if in && usable && internal && id != nil {
			res = append(res, id)
		}
		id, usable, internal = nil, true, false
	}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			end()
			in = strings.HasPrefix(l, "[stream]")
			continue
		}
		m := reRuleLine.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		switch m[1] {
		case "group":
			internal = strings.TrimSpace(m[2]) == "internal"
		case "flags":
		case "property":
			p := reRuleProp.FindStringSubmatch(l)
			if p == nil {
				usable = false
				continue
			}
			k, v := p[1], p[3]
			if k == "media.name" {
				if p[2] == "startswith" {
					v += " " + eqStreamName
				}
				id = identity{{k, v}, {eqMark, "1"}}
			} else {
				id = identity{{k, v}, {"media.name", eqStreamName}, {eqMark, "1"}}
			}
		default: // also needs a program, a client, a user, ...: not for us
			usable = false
		}
	}
	end()
	return res
}

// policyTexts reads the policy files in the order the policy module does.
func policyTexts() []string {
	d := filepath.Dir(policyFile)
	files := []string{strings.TrimSuffix(d, ".d")}
	more, _ := filepath.Glob(filepath.Join(d, "*.conf"))
	var res []string
	for _, f := range append(files, more...) {
		if b, err := os.ReadFile(f); err == nil {
			res = append(res, string(b))
		}
	}
	return res
}

func identityCandidates() []identity {
	ids := []identity{ownIdentity}
	for _, t := range policyTexts() {
		for _, id := range internalRules(t) {
			// not our own rules again
			if n := id.get("media.name"); (n != eqStreamName || len(id) > 2) && n != "Remapped Stream" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// findIdentity returns the first identity the running sound service puts in
// the group "internal". An equalizer that is there already proves its own;
// else a test stream asks (probe); when that is impossible, our own rule
// counts if its file is older than the sound service (ruleOlder). sure is
// false when nothing could be asked, so it is worth trying again.
func findIdentity(ids []identity, ins []input, probe func(identity) (string, error), ruleOlder func() bool) (id identity, ok, sure bool) {
	for _, c := range ids {
		for _, in := range ins {
			if isEqStream(in) && in.props["policy.group"] == "internal" && c.matches(in) {
				return c, true, true
			}
		}
	}
	sure = true
	for _, c := range ids {
		g, err := probe(c)
		if err != nil {
			log.Printf("policy test stream: %v", err)
			sure = false
			break
		}
		if g == "internal" {
			return c, true, true
		}
	}
	if !sure && ruleOlder() {
		return ids[0], true, true
	}
	return nil, false, sure
}

// matches: the stream carries the identity (an equalizer loaded by the .pa
// file or an older version has no mark).
func (id identity) matches(in input) bool {
	for _, p := range id {
		if p.k != eqMark && in.props[p.k] != p.v {
			return false
		}
	}
	return true
}

// probeGroup plays silence for a moment as a stream with these properties
// and returns the policy group the sound service gave it. It plays on a null
// output where there is one, so no output wakes up.
func probeGroup(id identity) (string, error) {
	tag := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	args := []string{"--playback", "--raw", "--latency-msec=100", "--property=sfeq.probe=" + tag}
	for _, p := range id {
		if p.k != eqMark {
			args = append(args, "--property="+p.k+"="+p.v)
		}
	}
	if out, err := pactl("list", "short", "sinks"); err == nil {
		for _, k := range parseShortSinks(out) {
			if strings.Contains(k.driver, "null") && k.name != standinSink {
				args = append(args, "--device="+k.name)
				break
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	zero, err := os.Open("/dev/zero")
	if err != nil {
		return "", err
	}
	defer zero.Close()
	cmd := exec.CommandContext(ctx, "pacat", args...)
	cmd.Env = cLocaleEnv(os.Environ())
	cmd.Stdin = zero
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	for ctx.Err() == nil {
		for _, in := range inputs() {
			if in.props["sfeq.probe"] == tag {
				return in.props["policy.group"], nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", fmt.Errorf("the test stream did not show up")
}

var known struct {
	sync.Mutex
	at    time.Time // start of the sound service the answer is for
	asked time.Time
	sure  bool
	id    identity
	ok    bool
}

// liveIdentity is findIdentity on the running sound service, asked once per
// run of it; when it could not be asked, again after a minute.
func liveIdentity() (id identity, ok, sure bool) {
	known.Lock()
	defer known.Unlock()
	st := soundServiceStart()
	if !known.asked.IsZero() && known.at.Equal(st) && (known.sure || time.Since(known.asked) < time.Minute) {
		return known.id, known.ok, known.sure
	}
	id, ok, sure = findIdentity(identityCandidates(), inputs(), probeGroup, policyRuleLoaded)
	known.at, known.asked, known.sure, known.id, known.ok = st, time.Now(), sure, id, ok
	if ok {
		log.Printf("the sound service keeps streams named %q internal", id.get("media.name"))
	}
	return id, ok, sure
}

// ---------- loading ----------

// loadArgsFor fills in the load-module line of the .pa file. desc is the
// sink's description, "" for the main one; slot is the one of a Bluetooth
// equalizer (sounds.go), 0 for none.
func loadArgsFor(base []string, name, master, plugin, desc string, slot int, id identity) []string {
	args := append([]string{}, base...)
	for i, a := range args {
		switch {
		case strings.HasPrefix(a, "sink_name="):
			args[i] = "sink_name=" + name
		case strings.HasPrefix(a, "sink_master="):
			args[i] = "sink_master=" + master
		case strings.HasPrefix(a, "plugin=") && plugin != "":
			args[i] = "plugin=" + plugin
		case strings.HasPrefix(a, "label=") && slot > 0:
			args[i] = "label=" + slotLabel + strconv.Itoa(slot)
		case strings.HasPrefix(a, "sink_properties="):
			if desc == "" {
				desc = "Equalizer"
			}
			// never with eqroute.Property: that is for the ones that are
			// there from the start to the end of the sound service
			args[i] = "sink_properties=device.description=" + desc
		case strings.HasPrefix(a, "sink_input_properties="):
			args[i] = id.moduleArg()
		}
	}
	return args
}

// livePlugin is the installed plugin under its own revision's name, next to
// the one the .pa file names. A live load must use it: the plain name gives
// the copy the sound service already has. "" when it is missing.
func livePlugin(base []string) string {
	for _, a := range base {
		if p, ok := strings.CutPrefix(a, "plugin="); ok {
			if pluginRev == "" {
				return p
			}
			p = strings.TrimSuffix(p, ".so") + "-" + pluginRev + ".so"
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

// loadEq loads an equalizer on an output.
func loadEq(name, master, desc string, slot int, id identity) error {
	base := loadArgs()
	plugin := livePlugin(base)
	if plugin == "" {
		return fmt.Errorf("the plugin file is missing")
	}
	_, err := pactl(append([]string{"load-module"}, loadArgsFor(base, name, master, plugin, desc, slot, id)...)...)
	return err
}

// maybeCall: a call is running, or the sound service did not say.
func maybeCall() bool {
	out, err := looks.list("sink-inputs")
	if errors.Is(err, errNoRouteOutput) {
		// then the route tells, not appCall: that one stays as it was as long
		// as the streams cannot be read, and what waits for the end of the
		// call is what brings the output back
		to := routeTarget(looks.last("modules"))
		return callRoute(to) || btCallCard() != ""
	}
	return err != nil || callRunning(parseInputs(out))
}

// callRoute: the policy plays a call there. "bta2dpforalien" is the music of
// an Android app.
func callRoute(target string) bool {
	return strings.HasSuffix(target, "forcall") || strings.HasSuffix(target, "foralien") && !strings.HasPrefix(target, "bta2dp")
}

// callRunning: a call plays or records through the sound service; nothing
// is loaded then.
func callRunning(ins []input) bool {
	for _, in := range ins {
		if strings.HasSuffix(in.props["policy.group"], "call") {
			return true
		}
	}
	return btCallCard() != ""
}

var (
	ensureMu sync.Mutex
	// start time of the sound service ensureSink last tried to load the
	// equalizer into
	lastLoadTry time.Time
)

// ensureSink makes sure the main equalizer sink exists and runs the
// installed plugin, never unloading one.
//   - It does: learn which output it plays on.
//   - Only an older plugin is loaded (an update): the new one is loaded
//     beside it, on the same output; route() moves the streams. Not where
//     the policy itself starts music on the older one (placed.go).
//   - None is loaded (a fresh install, or zz-sfeq.pa failed, for example
//     because this device has no sink.deep_buffer): it is loaded on the
//     output found at run time (findMaster).
//
// One attempt per run of the sound service, never during a call.
func ensureSink() {
	ensureMu.Lock()
	defer ensureMu.Unlock()
	out, err := looks.list("sinks")
	if err != nil {
		return
	}
	sk := parseSinks(out)
	mains := mainEqs(sk)
	if len(mains) > 0 {
		unsupported.Store(false)
		needsRestart.Store(false)
		for _, s := range mains {
			if s.master != "" && !strings.HasPrefix(s.master, "bluez_sink.") && !strings.Contains(s.master, "null") {
				setMaster(s.master)
			}
		}
		if anyCurrent(mains) {
			oldPlugin.Store(false)
			return
		}
	}
	insOut, err := looks.list("sink-inputs")
	if errors.Is(err, errNoGuard) {
		oldPlugin.Store(len(mains) > 0) // until the next start of the sound service
	}
	if err != nil {
		return // whether the policy starts music there or a call runs is not known
	}
	ins := parseInputs(insOut)
	if placedOn(sk, ins) != "" {
		// the policy starts music on this one until the sound service starts
		// again; it keeps working with the version from before the update
		oldPlugin.Store(true)
		return
	}
	st := soundServiceStart()
	if st.Equal(lastLoadTry) || startArgs() == nil || callRunning(ins) {
		return
	}
	id, ok, sure := liveIdentity()
	if !ok {
		if sure {
			lastLoadTry = st
		}
		if len(mains) > 0 {
			oldPlugin.Store(true)
		} else if !needsRestart.Swap(true) {
			log.Printf("the sound service does not know the policy rule yet and has none of its own that fits: the equalizer starts after a restart of the sound")
		}
		return
	}
	needsRestart.Store(false)
	lastLoadTry = st
	m := master()
	if len(mains) == 0 || m == "" {
		m = findMaster()
	}
	if m == "" {
		if !unsupported.Swap(true) {
			log.Printf("no usable phone output found: the equalizer cannot be loaded on this device")
		}
		return
	}
	name := liveName(eqSink, sk)
	if name == "" {
		oldPlugin.Store(true)
		return
	}
	if err := loadEq(name, m, "", 0, id); err != nil {
		log.Printf("load %s on %s: %v", name, m, err)
		oldPlugin.Store(len(mains) > 0)
		return
	}
	log.Printf("loaded %s (plugin %s) on %s", name, pluginRev, m)
	unsupported.Store(false)
	oldPlugin.Store(false)
	setMaster(m)
	askRouteSoon()
	resetRouting() // streams already on the older one move over too
}
