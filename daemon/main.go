// sfeq: user service for the Sailfish OS system-wide equalizer and enhancer.
//
//   - Keeps the equalizer settings (~/.config/sfeq/settings.json) and writes
//     them for the LADSPA plugin to ~/.config/sfeq/bands: 19 little-endian
//     floats [enabled, preamp dB, 10 band gains dB, width, bass, loudness
//     (0..1), speaker protection, Bluetooth protection (0/1), call duck,
//     output number]. Every output has its own sound; an equalizer on a
//     Bluetooth device gets it in a file of its own, bands-bt1 ... (see
//     sounds.go).
//     The plugin reads that file 20 times a second in a helper thread. It
//     is only ever updated in place, never truncated: plugins before this one, which
//     stay loaded until the sound service restarts, have it mmapped.
//   - Routes audio through the equalizer. The main equalizer sink
//     (sink.sfeq, loaded at sound service start by zz-sfeq.pa) always plays
//     on the phone's own output and is never moved or unloaded (unloading
//     it live crashes this PulseAudio build). For each Bluetooth sink a
//     second instance, sink.sfeq_bt_<device>, is loaded with that sink as
//     master; when the Bluetooth sink goes away PulseAudio kills that
//     filter with it, by design. Media and game streams that the policy
//     puts on the phone output or on a Bluetooth sink are moved to the
//     matching equalizer sink, once per placement (see tracker.go). When
//     the equalizer is turned off or the service stops they are moved back
//     to the output, and so are the streams of an equalizer whose own
//     stream stalls (see policy.go).
//   - On phones where that is possible the policy itself starts music for the
//     speaker and wired headphones on the main equalizer, so nothing has to
//     be moved there (see placed.go).
//   - Takes a new version of the plugin, or a fresh install, into use in the
//     running sound service (see live.go), without a restart. It never
//     loads a sink unless the running sound service is known to keep its
//     stream in the policy group "internal": otherwise the policy moves that
//     stream on route changes and can silence or crash the sound service.
//     Once loaded, the group the equalizer's stream really got is checked;
//     if it is not "internal", nothing is routed (compatibility mode).
//   - Calls, alarms, ringtones and system sounds are left alone.
//   - D-Bus API on the session bus for the settings app: org.sfeq
//     /org/sfeq State() -> JSON, Set(JSON), SetCallMusic(int),
//     SetBtDeviceCodec(address, codec), SetBtQuality(bool),
//     SetSound(output, JSON), ForgetSound(output),
//     RestartSound(from) -> why not; signals CallChanged(bool), OutputChanged().
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"log"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	eqSink = "sink.sfeq"
	nBands = 10
	// The sound service runs this file at its start; it holds the
	// load-module line of the equalizer sink.
	paFile = "/etc/pulse/default_sailfish.pa.d/zz-sfeq.pa"
)

// master is the phone's own output the equalizer plays on when no
// Bluetooth headphones are in use: the one the equalizer sink was loaded
// with (read from the sink, see ensureSink), or the output found at run
// time (see findMaster); "" until known. Guarded by masterMu.
var (
	masterMu   sync.Mutex
	masterName string
	// no usable output on this device: the equalizer cannot be loaded
	unsupported atomic.Bool
	// the running sound service has no policy rule the equalizer can use: it
	// starts at the next restart of the sound
	needsRestart atomic.Bool
)

func master() string {
	masterMu.Lock()
	defer masterMu.Unlock()
	return masterName
}

func setMaster(n string) {
	masterMu.Lock()
	changed := masterName != n
	masterName = n
	masterMu.Unlock()
	if changed {
		log.Printf("phone output: %s", n)
	}
}

// Policy groups whose audio goes through the equalizer.
var eqGroups = map[string]bool{"player": true, "game": true}

type settings struct {
	Enabled bool             `json:"enabled"`
	Preamp  float64          `json:"preamp"`
	Gains   [nBands]float64  `json:"gains"`
	Preset  string           `json:"preset"`
	Custom  *[nBands]float64 `json:"custom,omitempty"`
	// Enhancer amounts, 0..100 %.
	Width    float64 `json:"width"`
	Bass     float64 `json:"bass"`
	Loudness float64 `json:"loudness"`
	Enhancer string  `json:"enhancer"`
	// Kept so older settings files still read; the speaker protection can
	// no longer be turned off.
	NoSpeakerProtect bool `json:"noSpeakerProtect,omitempty"`
	// The user turned the Bluetooth protection off (it is on by default and
	// only ever applies while a Bluetooth device is the output). Each device
	// has its own in Sounds; in the file this one is for older versions.
	NoBtProtect bool `json:"noBtProtect,omitempty"`
	// Bluetooth HD voice (off by default).
	HDVoice bool `json:"hdVoice,omitempty"`
	// Per Bluetooth device (by address): the level the user chose, what was
	// learned about it. Kept by the service: Set leaves it
	// alone, SetBtDeviceCodec changes it.
	BtDevices map[string]btDevice `json:"btDevices,omitempty"`
	// The user turned off everything about the quality of Bluetooth music
	// (btcodec.go). Set only through SetBtQuality.
	NoBtQuality bool `json:"noBtQuality,omitempty"`
	// The sound of every output: "speaker", "wired" and Bluetooth devices by
	// address. The one at the top is that of the output in use (sounds.go).
	Sounds map[string]sound `json:"sounds,omitempty"`
	// Music level during app calls, 0..100 % of the normal music volume;
	// nil: 100. Set only through SetCallMusic.
	CallMusic *int `json:"callMusic,omitempty"`
	// Microphone in app calls: "" (the phone's, headphones stay in music
	// mode) or "headset" (headphones switch to their call profile for the
	// call). See appmic.go.
	AppCallMic string `json:"appCallMic,omitempty"`
}

var (
	mu   sync.Mutex
	cur  = settings{Preset: "flat"}
	home = func() string {
		if h := os.Getenv("HOME"); h != "" {
			return h
		}
		return "/home/defaultuser"
	}()
	dir          = filepath.Join(home, ".config", "sfeq")
	settingsPath = filepath.Join(dir, "settings.json")
	bandsPath    = filepath.Join(dir, "bands")
)

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(lo, math.Min(hi, v))
}

const btPrefix = "sink.sfeq_bt_"

var saveMu sync.Mutex

// save writes the settings as they are now; mu must not be held. One at a
// time, so that an older state never replaces a newer one.
func save() error {
	saveMu.Lock()
	defer saveMu.Unlock()
	mu.Lock()
	s := cur
	mu.Unlock()
	b, err := json.MarshalIndent(forOlder(s), "", "  ")
	if err != nil {
		return err
	}
	tmp := settingsPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, settingsPath)
}

// ---------- D-Bus API ----------

type api struct{}

var serviceSince = time.Now()

func (api) State() (string, *dbus.Error) {
	// pactl calls before taking mu, so a slow sound service cannot block Set
	active, msbc := sinkExists(), msbcLoaded()
	hdSince := time.Time{}
	if fi, err := os.Stat(hdFlag); err == nil {
		hdSince = fi.ModTime()
	}
	flag := !hdSince.IsZero()
	bt := currentBtDevice()
	silent, linked := silentDevices()
	cm, cg := compatState()
	rules := callRulesState()
	steps := soundSteps(active)
	limits := limitedTo(placedUnseen())
	since := int64(0)
	if t := soundServiceStart(); !t.IsZero() {
		since = t.UnixMilli()
	}
	hdPending, hdNone := hdState(msbc, hdSince, soundServiceStart())
	mu.Lock()
	defer mu.Unlock()
	if bt != nil {
		// as set now, also before the next check
		bt.show(cur.BtDevices[bt.Addr].Codec, levelWanted(bt.Addr))
	}
	states := outputStates(cur, outs, batteryLevels())
	for i, o := range states {
		states[i].Linked = !o.Connected && linked[o.Key]
	}
	top := cur
	top.Sounds = nil // in Outputs
	kind := outs.active
	st := struct {
		settings
		// the output in use (its sound is the one above) and all that have a sound
		Output    string        `json:"output"`
		Outputs   []outputState `json:"outputs"`
		Active    bool          `json:"active"`
		Speaker   bool          `json:"speaker"`   // the phone's loudspeaker is the output (speaker protection always applies)
		Bluetooth bool          `json:"bluetooth"` // a Bluetooth device is the output (Bluetooth protection applies unless turned off)
		// HD voice was switched on or off since the sound service started:
		// takes effect after a restart of the sound
		HDVoicePending bool `json:"hdVoicePending"`
		// HD voice is on but the audio chip refused bt_wbs: stays narrowband
		HDVoiceRefused bool `json:"hdVoiceRefused"`
		// HD voice cannot be switched on on this phone
		HDVoiceMissing bool `json:"hdVoiceMissing"`
		// no usable output on this device: the equalizer cannot work here
		Unsupported bool `json:"unsupported"`
		// nothing could be loaded into the running sound service
		Restart bool `json:"restart"`
		// how many restarts of the sound are left for the equalizer itself and
		// for where music starts, 0: none would change that (waiting.go)
		SoundSteps int `json:"soundSteps"`
		// an app call (Discord, ...) is running; the music level for app
		// calls, 0..100 % of the normal music volume
		AppCall        bool `json:"appCall"`
		CallMusicLevel int  `json:"callMusicLevel"`
		// the connected Bluetooth music device, if any
		BtDevice *btDeviceState `json:"btDevice,omitempty"`
		// devices that are connected but no sound can go to
		BtSilent []btSilent `json:"btSilent,omitempty"`
		// compatibility mode: the equalizer's own stream is not in the
		// policy group "internal" on this phone, so no stream is routed
		// through it (CompatGroup: the group it got)
		Compat      bool   `json:"compat"`
		CompatGroup string `json:"compatGroup,omitempty"`
		// an update is installed but its plugin could not be loaded into the
		// running sound service: the version before it is still in use
		OldPlugin bool `json:"oldPlugin"`
		// the app call routing the sound service uses: "" the installed one,
		// "old", "missing" (until its next start) or "unknown"
		CallRules string `json:"callRules,omitempty"`
		// since when the sound service and this one run (0: not known): the
		// app sees by them that "Restart sound" is done
		SoundSince   int64 `json:"soundSince"`
		ServiceSince int64 `json:"serviceSince"`
		// a restart of the sound is advised (soundrun.go)
		SoundAdvice bool `json:"soundAdvice"`
		// what the equalizer is limited to in this sound service (nooutput.go)
		Limited string `json:"limited,omitempty"`
		// only until the phone starts again
		LimitedNow bool `json:"limitedNow,omitempty"`
	}{top, outs.active, states, active, kind == outSpeaker, isBtKey(kind), hdPending, cur.HDVoice && !flag && !msbc && hdRefused.Load(), hdNone, unsupported.Load(), needsRestart.Load(), steps, appCall.Load(), callLevel(cur), bt, silent, cm, cg, oldPlugin.Load(), rules, since, serviceSince.UnixMilli(), soundCalls.advised(), limits, limits != "" && guardLater.Load()}
	b, _ := json.Marshal(st)
	return string(b), nil
}

func (api) Set(js string) *dbus.Error {
	var in struct {
		settings
		// the output the sound is for: the one in use may have changed since
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(js), &in); err != nil {
		return dbus.MakeFailedError(err)
	}
	s := in.settings
	mu.Lock()
	key := in.Output
	if key == "" {
		key = outs.active // an app from before this version
	}
	if _, ok := cur.Sounds[key]; ok {
		s.Sounds = withSound(cur.Sounds, key, s.sound())
	} else {
		s.Sounds = cur.Sounds // forgotten in the meantime
	}
	s.setSound(s.Sounds[outs.active])
	s.CallMusic = cur.CallMusic     // only SetCallMusic changes it
	s.NoBtQuality = cur.NoBtQuality // only SetBtQuality changes it
	s.BtDevices = cur.BtDevices     // only the service and SetBtDeviceCodec change it
	hdChanged := cur.HDVoice != s.HDVoice
	if s.AppCallMic != "headset" {
		s.AppCallMic = ""
	}
	micChanged := cur.AppCallMic != s.AppCallMic
	cur = s
	mu.Unlock()
	if hdChanged {
		resetHDFailure()
		go applyHDFlag()
	}
	if micChanged {
		go checkAppMic()
	}
	if err := storeSounds(); err != nil {
		return err
	}
	go route() // on: routes the streams; off: moves them back to the output
	return nil
}

// ---------- routing ----------

// cLocaleEnv returns env with every locale variable replaced by the C
// locale. pactl translates its labels and event lines ("Sink #", "Event
// 'new' on ...") into the phone's language, and the parsers here read them.
func cLocaleEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "LANG" || k == "LANGUAGE" || strings.HasPrefix(k, "LC_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "LC_ALL=C", "LANG=C")
}

// pactlCommand builds a pactl run in the C locale; ctx may be nil for the
// long-running subscribe.
func pactlCommand(ctx context.Context, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	if ctx == nil {
		cmd = exec.Command("pactl", args...)
	} else {
		cmd = exec.CommandContext(ctx, "pactl", args...)
	}
	cmd.Env = cLocaleEnv(os.Environ())
	return cmd
}

// pactl asks the sound service directly, or changes something there; see
// looks.list for what is only looked at.
func pactl(args ...string) (string, error) {
	if len(args) == 2 && args[0] == "list" {
		return askApart(args[1])
	}
	return pactlNow(args...)
}

// pactlNow does not wait for its turn with the lists.
func pactlNow(args ...string) (string, error) { return pactlIn(pactlFor, args...) }

// pactlIn waits for the answer only so long.
func pactlIn(limit time.Duration, args ...string) (string, error) {
	out, err := runPactlFor(limit, args...)
	if args[0] == "move-sink-input" {
		looks.movedStream()
	} else if changesSound(args) {
		looks.changed(true)
	}
	return out, err
}

// fakePactl replaces it in tests.
var fakePactl atomic.Pointer[func(args ...string) (string, error)]

func runPactl(args ...string) (string, error) { return runPactlFor(pactlFor, args...) }

func runPactlFor(limit time.Duration, args ...string) (string, error) {
	if f := fakePactl.Load(); f != nil {
		return (*f)(args...)
	}
	if touchesStreams(args) {
		if err := routeGuard(); err != nil {
			return "", err
		}
	}
	return execPactl(limit, args...)
}

const pactlFor = 5 * time.Second // the longest wait for an answer

// execPactl asks without the check of runPactl; replaced in tests.
var execPactl = func(limit time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := pactlCommand(ctx, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// sinks: index -> name, as before when the sound service does not answer.
func sinks() map[string]string {
	m := map[string]string{}
	for _, s := range parseSinks(looks.last("sinks")) {
		m[s.idx] = s.name
	}
	return m
}

func sinkExists() bool {
	for _, n := range sinks() {
		if isMainEq(n) {
			return true
		}
	}
	return false
}

var (
	reInput  = regexp.MustCompile(`^Sink Input #(\d+)`)
	reSink   = regexp.MustCompile(`^\s+Sink: (\d+)`)
	reCorked = regexp.MustCompile(`^\s+Corked: (\S+)`)
	reModule = regexp.MustCompile(`^\s+Owner Module: (\d+)`)
	reProp   = regexp.MustCompile(`^\s+([a-z0-9._-]+) = "(.*)"$`)
)

type input struct {
	id, sink string
	corked   bool
	module   string // owner module, "" for client streams
	props    map[string]string
}

func inputs() []input {
	out, err := looks.list("sink-inputs")
	if err != nil {
		return nil
	}
	return parseInputs(out)
}

// parseInputs reads `pactl list sink-inputs` (C locale).
func parseInputs(out string) []input {
	var res []input
	var c *input
	for _, l := range strings.Split(out, "\n") {
		if m := reInput.FindStringSubmatch(l); m != nil {
			res = append(res, input{id: m[1], props: map[string]string{}})
			c = &res[len(res)-1]
			continue
		}
		if c == nil {
			continue
		}
		if m := reSink.FindStringSubmatch(l); m != nil {
			c.sink = m[1]
		} else if m := reCorked.FindStringSubmatch(l); m != nil {
			c.corked = m[1] == "yes"
		} else if m := reModule.FindStringSubmatch(l); m != nil {
			c.module = m[1]
		} else if m := reProp.FindStringSubmatch(l); m != nil {
			c.props[m[1]] = m[2]
		}
	}
	return res
}

var routeMu sync.Mutex

// route sends media streams through the equalizer on the output the policy
// chose for them: the phone output through sink.sfeq, a Bluetooth sink
// through its own instance, loaded here when missing. Equalizer streams
// themselves are never moved. A stream is moved when it is new, or when
// the policy put it on another output since (headphones connected), never
// twice for the same placement; a stream the policy keeps moving back is
// left alone (see moveTracker). When the equalizer is turned off the
// streams are moved back to the output.
func route() {
	routeMu.Lock()
	defer routeMu.Unlock()
	defer publishPaused()
	defer func() { looks.calm(startsRight()) }()
	mu.Lock()
	enabled := cur.Enabled
	mu.Unlock()
	// during an app call media goes through the equalizer sink even with
	// the equalizer off (the plugin then only applies the call level)
	release, reset := gate.step(enabled || appCall.Load())
	if release {
		log.Printf("equalizer off: the music goes on without it")
		releaseStreams()
	}
	if reset {
		tracker.reset()
		clear(pausedEq)
	}
	returnDisplaced()
	if !gate.on {
		if sk, ins, ok := soundState(); ok {
			leavePlaced(sk, ins)
		}
		return
	}
	sk, ins, ok := soundState()
	if !ok || len(mainEqs(sk)) == 0 {
		return
	}
	present := map[string]bool{}
	for _, s := range sk {
		present[s.name] = true
	}
	// forget load failures of Bluetooth sinks that are gone
	for bt := range failedBt {
		if !present[bt] {
			delete(failedBt, bt)
		}
	}
	for id, bt := range strayBtEqs(sk, ins) {
		if _, err := pactl("move-sink-input", id, bt); err != nil {
			log.Printf("move the equalizer %s back to %s: %v", id, bt, err)
		}
	}
	// check, don't assume: the policy rule must really have put the
	// equalizer's stream in the group "internal"
	mainEq, bad := chooseEq(mainEqs(sk), ins, pausedEq)
	// one equalizer per Bluetooth sink, with the installed plugin
	loaded := false
	for _, s := range sk {
		if bad != "" || !isBtMusic(s.name) {
			continue
		}
		base := btEqName(s.name)
		older := btEqs(sk, base)
		if anyCurrent(older) {
			continue
		}
		if !failedBt[s.name].due(looks.clock()) {
			continue
		}
		if channelStarts(s.name) {
			continue // its own stream would come in the middle of that
		}
		if inCall() { // nothing is changed on the device then
			sweepAgain.Store(true)
			continue
		}
		if n := liveName(base, sk); n != "" && !pausedEq[n] {
			slot := freeSlot(sk, btKeyOf(s.name))
			if slot, ok = loadBtEq(s.name, n, slot); !ok {
				continue
			}
			loaded = true
			sk = withLoaded(sk, n, slot) // the next device must not get its slot
			tracker.reset()              // the streams already there move over too
		}
	}
	if loaded {
		// after the streams moved: until then an older equalizer that shares
		// the phone's file may still play
		defer func() { go checkOutput() }()
		if sk, ins, ok = soundState(); !ok {
			return
		}
	}
	// the sinks whose streams go to an equalizer: the output it plays on,
	// and the other equalizers on that output (an older plugin)
	eqFor := map[string]string{} // sink index -> equalizer sink name
	use := func(out, eq string, cands []sinkInfo) {
		if eq == "" {
			return
		}
		eqFor[out] = eq
		for _, c := range cands {
			if c.name != eq {
				eqFor[c.idx] = eq
			}
		}
	}
	if m, ok := findSink(sk, master()); ok {
		use(m.idx, mainEq, mainEqs(sk))
	}
	for _, s := range sk {
		if s.route && !isMainEq(s.name) {
			use(s.idx, mainEq, nil) // the equalizer was not there at the start
		}
	}
	for _, s := range sk {
		if bad != "" || !isBtMusic(s.name) {
			continue
		}
		cands := btEqs(sk, btEqName(s.name))
		var e string
		e, bad = chooseEq(cands, ins, pausedEq)
		use(s.idx, e, cands)
	}
	to := mainEq
	if bad != "" {
		to = "" // the phone's output itself
	}
	ins = leaveGoneEqs(sk, ins, to, moveStream)
	if bad != "" {
		if setCompat(true, bad) {
			releaseStreams()
			askRouteSoon() // the policy must not start music there either
		}
		leavePlaced(sk, ins)
		return
	}
	if compat.Load() {
		setCompat(false, "")
		askRouteSoon()
	}
	leavePlaced(sk, ins)
	names := map[string]string{}
	for _, s := range sk {
		names[s.idx] = s.name
	}
	ids := map[string]bool{}
	now := time.Now()
	for _, in := range ins {
		ids[in.id] = true
		if isEqStream(in) || !eqGroups[in.props["policy.group"]] {
			continue
		}
		on := names[in.sink]
		e, ok := eqFor[in.sink]
		if !ok {
			tracker.seen(in.id, on) // already on an equalizer, or elsewhere
			continue
		}
		move, gaveUp := tracker.shouldMove(in.id, on, now)
		if gaveUp {
			log.Printf("stream %s (%s): the policy moves it back to %s, leaving it there", in.id, in.props["application.name"], on)
		}
		if !move {
			continue
		}
		if _, err := pactl("move-sink-input", in.id, e); err != nil {
			log.Printf("move %s (%s) to %s: %v", in.id, in.props["application.name"], e, err)
			continue
		}
		tracker.moved(in.id, on, e)
	}
	tracker.forget(ids)
}

// btEqName: sink.sfeq_bt_<device id> for bluez_sink.<device id>.<profile>
func btEqName(bt string) string {
	d := strings.TrimPrefix(bt, "bluez_sink.")
	if i := strings.Index(d, "."); i >= 0 {
		d = d[:i]
	}
	return btPrefix + d
}

var channelTimer *time.Timer // guarded by routeMu

// channelStarts: the music channel of the device behind this output is just
// being set up or started. Then the routing looks again soon.
func channelStarts(sink string) bool {
	info, err := bluez.lookup(btKeyOf(sink))
	if err != nil || info.transport != "pending" {
		return false
	}
	if channelTimer != nil {
		channelTimer.Stop()
	}
	channelTimer = time.AfterFunc(btPending, route)
	return true
}

// isBtMusic: the output of a Bluetooth device in music mode. Its output for
// calls has the same name up to the profile at the end.
func isBtMusic(sink string) bool {
	rest, ok := strings.CutPrefix(sink, "bluez_sink.")
	_, profile, _ := strings.Cut(rest, ".")
	return ok && !strings.HasSuffix(profile, "head_unit")
}

// btFail: an equalizer could not be loaded on a Bluetooth sink. Not tried
// again on every event, but a few times later, in case it was a bad moment.
type btFail struct {
	n    int
	next time.Time
}

var btFailWaits = []time.Duration{10 * time.Second, time.Minute, 10 * time.Minute}

func (f btFail) due(now time.Time) bool {
	return f.n == 0 || f.n <= len(btFailWaits) && !now.Before(f.next)
}

func (f btFail) again(now time.Time) btFail {
	if f.n++; f.n <= len(btFailWaits) {
		wait := btFailWaits[f.n-1]
		f.next = now.Add(wait)
		time.AfterFunc(wait+time.Second, route)
	}
	return f
}

// failedBt goes with the sink.
var failedBt = map[string]btFail{}

// replaced in tests
var (
	eqIdentity = liveIdentity
	loadBtSink = loadEq
)

// loadBtEq loads an equalizer instance on a Bluetooth sink, with a stream
// name the running sound service is known to keep in the group "internal", and
// tells which slot it got.
func loadBtEq(bt, name string, slot int) (int, bool) {
	id, ok, _ := eqIdentity()
	if !ok {
		sweepAgain.Store(true)
		return 0, false
	}
	if slot > 0 {
		// its sound has to be there before its first sample
		if err := prepareSlot(slot, btKeyOf(bt)); err != nil {
			log.Printf("bands: %v", err)
			slot = 0
		}
	}
	if err := loadBtSink(name, bt, "Equalizer_(Bluetooth)", slot, id); err != nil {
		log.Printf("load equalizer on %s: %v", bt, err)
		failedBt[bt] = failedBt[bt].again(looks.clock())
		return 0, false
	}
	delete(failedBt, bt)
	log.Printf("equalizer loaded on %s (plugin %s)", bt, pluginRev)
	return slot, true
}

// soundState reads the sinks and streams.
func soundState() ([]sinkInfo, []input, bool) {
	out, err := looks.list("sinks")
	if err != nil {
		return nil, nil, false
	}
	insOut, err := looks.list("sink-inputs")
	if err != nil {
		return nil, nil, false
	}
	return parseSinks(out), parseInputs(insOut), true
}

// release moves every stream that plays through an equalizer to the output
// that equalizer plays on (used when the package is removed, so nothing
// goes silent; the equalizer sinks stay loaded until the sound service
// restarts or their Bluetooth sink goes away).
func release() {
	releaseHDVoice()
	clearStandin(liveParkOps(), true)
	findStalled()
	releaseStreams()
	passThrough()
	guardNow(false)
}

// releaseStreams moves every stream that plays through an equalizer to
// the output that equalizer plays on. Equalizer streams stay where they are,
// and so does the music on the one where the policy starts it (placed.go):
// that one passes it on unchanged.
func releaseStreams() {
	out, err := looks.list("sinks")
	if err != nil {
		return
	}
	sk, ins := parseSinks(out), inputs()
	stay := placedOn(sk, ins)
	leavePlaced(sk, ins)
	var eqs []string
	for _, k := range sk {
		if isEqSinkName(k.name) && k.name != stay {
			eqs = append(eqs, k.name)
		}
	}
	releaseFrom(sk, ins, eqs)
}

// loadArgs returns the module name and arguments of the equalizer's
// load-module line in paFile, or nil if there is none or its plugin file
// is missing (the .pa file skips the line then too).
func loadArgs() []string {
	b, err := os.ReadFile(paFile)
	if err != nil {
		return nil
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := fields(l)
		if len(f) < 2 || f[0] != "load-module" || f[1] != "module-ladspa-sink" {
			continue
		}
		for _, a := range f[2:] {
			if p, ok := strings.CutPrefix(a, "plugin="); ok {
				if _, err := os.Stat(p); err != nil {
					return nil
				}
			}
		}
		return f[1:]
	}
	return nil
}

// fields splits at blanks that are not between single quotes.
func fields(l string) []string {
	quote := false
	return strings.FieldsFunc(l, func(r rune) bool {
		if r == '\'' {
			quote = !quote
		}
		return !quote && (r == ' ' || r == '\t' || r == '\r')
	})
}

var reMaster = regexp.MustCompile(`(?m)^\s+device\.master_device = "([^"]+)"`)

// policyFile is the policy rule that makes the equalizer's own stream
// "internal". The policy module reads it only when the sound service starts.
const policyFile = "/etc/pulse/xpolicy.conf.d/sfeq.conf"

// soundServiceStart is when the running sound service started (its pid
// file is written then), zero if unknown.
func soundServiceStart() time.Time {
	if pid, err := os.Stat(filepath.Join(pulseRuntime(), "pid")); err == nil {
		return pid.ModTime()
	}
	return time.Time{}
}

// pulseRuntime is the folder with the sound service's socket and pid file.
func pulseRuntime() string {
	if rt := os.Getenv("PULSE_RUNTIME_PATH"); rt != "" {
		return rt
	}
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		rt = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	return filepath.Join(rt, "pulse")
}

// policyRuleLoaded: the running sound service started after the policy
// rule was installed, so it has read it.
func policyRuleLoaded() bool {
	fi, err := os.Stat(policyFile)
	if err != nil {
		return false
	}
	start := soundServiceStart()
	return !start.IsZero() && !changedAt(fi).After(start)
}

// watch follows sound service events and re-routes on new or changed
// streams; it restarts pactl subscribe when the sound service restarts.
func watch() {
	for {
		cmd := pactlCommand(nil, "subscribe")
		out, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			log.Printf("pactl subscribe: %v", err)
			time.Sleep(5 * time.Second)
			continue
		}
		serving.Store(true)
		checkGuard()   // before anything asks for the streams or moves one
		resetRouting() // a (re)started sound service numbers its streams anew
		ensureSink()
		mendRoute()
		askRouteSoon()
		soundCalls.forget()
		followSound()
		routeMu.Lock()
		clearStandin(lookingParkOps(), false)
		routeMu.Unlock()
		checkOutput()
		checkCallMusic()
		route()
		resetHDVoice()   // a (re)started sound service: the audio chip was reset too
		go applyHDFlag() // probe again if it failed while the sound service was down
		go checkHDVoice()
		go checkBtCodec()
		sweepAgain.Store(true) // look once more with the events, else the first song is asked for at once
		lines := make(chan soundEvent, 1024)
		go func() {
			for sc := bufio.NewScanner(out); sc.Scan(); {
				l := sc.Text()
				e := looks.event(l) // at once, also while the routing waits
				levelNews(l)
				if limited.Load() && strings.Contains(l, "'new' on module #") {
					go checkGuard() // it may have been loaded by hand
				}
				if soundCalls.event(l); e.when == evNow || strings.Contains(l, " on sink") || strings.Contains(l, " on card") || strings.Contains(l, " on source #") {
					lines <- e
				}
			}
			looks.changed(false) // at once: what is known is about the one that ended
			close(lines)
		}()
		followEvents(lines)
		_ = cmd.Wait()
		looks.changed(false)
		time.Sleep(2 * time.Second)
	}
}

// eventNeeds: what an event makes necessary, and how soon. All events that
// come until then are answered together.
type eventNeeds struct{ output, route, card bool }

const (
	soonOutput = 50 * time.Millisecond  // the speaker's protection depends on it
	soonRoute  = 150 * time.Millisecond // a new stream
	soonAgain  = 300 * time.Millisecond // the least between two rounds
)

func (n *eventNeeds) add(e soundEvent) (after time.Duration) {
	l := e.line
	switch e.when {
	case evQuiet, evWait:
		return 0
	case evNow: // that music counts now
		n.route, n.output, after = true, true, soonRoute
	}
	onSink, onInput, onCard := strings.Contains(l, " on sink #"), strings.Contains(l, " on sink-input #"), strings.Contains(l, " on card #")
	isNew, gone := strings.Contains(l, "'new'"), strings.Contains(l, "'remove'")
	if onInput && !gone || onSink && (isNew || gone) {
		n.route, after = true, soonRoute
	}
	if onSink || onCard || onInput && severalBt() { // with several, which one plays
		n.output, after = true, soonOutput
	}
	n.card = n.card || onCard
	return after
}

// followEvents answers the events until they end.
func followEvents(lines <-chan soundEvent) {
	var needs eventNeeds
	var last, at time.Time // of the last round, and the next one's
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		select {
		case e, ok := <-lines:
			if !ok {
				return
			}
			l := e.line
			adviseRestart()
			if strings.Contains(l, " on card") || strings.Contains(l, " on sink") {
				trialWake.Store(true)
			}
			if strings.Contains(l, " on card") || strings.Contains(l, " on sink-input") || strings.Contains(l, "'remove' on sink #") {
				watchLost()
			}
			if strings.Contains(l, " on card") {
				forgetSoon.Store(time.Now().Add(forgetEager).UnixNano())
			}
			after := needs.add(e)
			if after == 0 {
				continue
			}
			due := time.Now().Add(after)
			if again := last.Add(soonAgain); due.Before(again) {
				due = again
			}
			if at.IsZero() || due.Before(at) {
				at = due
				timer.Reset(time.Until(due))
			}
		case <-timer.C:
			n := needs
			needs, at, last = eventNeeds{}, time.Time{}, time.Now()
			if n.output {
				go checkOutput()
			}
			if n.card {
				go checkHDVoice()
				go checkBtCodec()
			}
			if n.route {
				checkCallMusic() // first: route() follows a call with the equalizer off
				route()
			}
			if n.route || n.card {
				go checkAppMic() // after checkCallMusic: it follows the app call
			}
		}
	}
}

func main() {
	looks.sleep = soundSleep.look
	log.SetFlags(0)
	if len(os.Args) > 1 && os.Args[1] == "--release" {
		release()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--diag" {
		if err := runDiag(); err != nil {
			log.Fatalf("diagnostic report: %v", err)
		}
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Fatal(err)
	}
	b, err := os.ReadFile(settingsPath)
	if err == nil {
		err = json.Unmarshal(b, &cur)
		if err != nil {
			// kept for a look: the next save writes a new one
			log.Printf("settings: %v (kept as %s.bad)", err, filepath.Base(settingsPath))
			if err := os.Rename(settingsPath, settingsPath+".bad"); err != nil {
				log.Printf("settings: %v", err)
			}
		}
	}
	m, changed := migrateBtDevices(cur.BtDevices)
	if changed {
		cur.BtDevices = m
	}
	if (migrateSounds(&cur) || changed) && err == nil {
		if err := save(); err != nil {
			log.Printf("settings: %v", err)
		}
	}
	cur.setSound(cur.Sounds[outs.active])
	for _, d := range cur.BtDevices {
		deviceNames.add(d.Name)
	}
	startOwnLog()
	closeTrials()
	if err := writeSounds(); err != nil {
		log.Printf("bands: %v", err)
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		log.Fatalf("session bus: %v", err)
	}
	busConn = conn
	if err := conn.Export(api{}, "/org/sfeq", "org.sfeq"); err != nil {
		log.Fatal(err)
	}
	if r, err := conn.RequestName("org.sfeq", dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		log.Fatalf("could not own org.sfeq: %v %v", r, err)
	}
	log.Printf("sfeq: equalizer %s", map[bool]string{true: "on", false: "off"}[cur.Enabled])
	go applyHDFlag()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		// never leave a player on the equalizer without the service
		routeMu.Lock()
		releaseStreams()
		dropSlots()
		passThrough()
		stopHDVoice()
		os.Exit(0)
	}()
	go liveBluez.watchDrops()
	go watchBatteries()
	if btQualityOn() {
		listenToRadios()
	}
	go runJobs([]*job{
		newJob(soundLook, lookAtSound),
		newJob(trialLook, lookAtTrials),
		newJob(forgetLook, lookAtForget),
	}, time.Tick(jobTick))
	watch()
}
