// sfeq: user service for the Sailfish OS system-wide equalizer and enhancer.
//
//   - Keeps the equalizer settings (~/.config/sfeq/settings.json) and writes
//     them for the LADSPA plugin to ~/.config/sfeq/bands: 17 little-endian
//     floats [enabled, preamp dB, 10 band gains dB, width, bass, loudness
//     (0..1), speaker protection, Bluetooth protection (0/1)]. The plugin reads that file 20 times a second. It is only
//     ever updated in place, never truncated: plugins before this one, which
//     stay loaded until the sound service restarts, have it mmapped.
//   - Routes audio through the equalizer. The main equalizer sink
//     (sink.sfeq, loaded at sound service start by zz-sfeq.pa) always plays
//     on the phone's own output and is never moved or unloaded (unloading
//     it live crashes this PulseAudio build). For each Bluetooth sink a
//     second instance, sink.sfeq_bt_<device>, is loaded with that sink as
//     master; when the Bluetooth sink goes away PulseAudio kills that
//     filter with it, by design. Media and game streams that the policy
//     puts on the phone output or on a Bluetooth sink are moved to the
//     matching equalizer sink. When the equalizer is off the plugin passes
//     audio through untouched, so streams never need to be moved back.
//   - Never loads a sink before the sound service has read the policy rule
//     (xpolicy.conf.d/sfeq.conf, read only at its start) that makes the
//     equalizer's own stream "internal": without it the policy moves that
//     stream on route changes and can silence or crash the sound service.
//     So right after a fresh install the equalizer starts after a restart
//     of the phone, and the app says so.
//   - Calls, alarms, ringtones and system sounds are left alone.
//   - D-Bus API on the session bus for the settings app: org.sfeq
//     /org/sfeq State() -> JSON, Set(JSON), SetCallMusic(int),
//     SetBtDeviceCodec(address, codec).
package main

import (
	"bufio"
	"context"
	"encoding/binary"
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
	// the output the .pa file attaches the equalizer to on current Jolla
	// phones; other devices may name their main output differently
	defaultMaster = "sink.deep_buffer"
	nBands        = 10
	// The sound service runs this file at its start; it holds the
	// load-module line of the equalizer sink.
	paFile = "/etc/pulse/default_sailfish.pa.d/zz-sfeq.pa"
)

// master is the phone's own output the equalizer plays on when no
// Bluetooth headphones are in use: the one the equalizer sink was loaded
// with (read from the sink, see learnMaster), or the detected main output
// of the device. Guarded by masterMu.
var (
	masterMu   sync.Mutex
	masterName = defaultMaster
	// no usable output on this device: the equalizer cannot be loaded
	unsupported atomic.Bool
	// installed after the sound service started: the equalizer starts at
	// the next restart of the phone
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
	// only ever applies while a Bluetooth device is the output).
	NoBtProtect bool `json:"noBtProtect,omitempty"`
	// Bluetooth HD voice (off by default).
	HDVoice bool `json:"hdVoice,omitempty"`
	// Bluetooth music codec, the default for all devices: "" (plain SBC),
	// "sbc_xq_453" or "sbc_xq_552".
	BtCodec string `json:"btCodec,omitempty"`
	// Per Bluetooth device (by address): its own level, refused levels,
	// whether it was told about SBC XQ. Kept by the service: Set leaves it
	// alone, SetBtDeviceCodec changes it.
	BtDevices map[string]btDevice `json:"btDevices,omitempty"`
	// Music level during app calls, 0..100 % of the normal music volume;
	// nil: 100. Set only through SetCallMusic.
	CallMusic *int `json:"callMusic,omitempty"`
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

// onSpeaker is true while the phone's own loudspeaker is the active output;
// the plugin then adds speaker protection (deep-bass cut, lower ceiling).
// Unknown counts as speaker, the safe side.
var onSpeaker atomic.Bool

// onBluetooth is true while the equalizer plays on a Bluetooth device; the
// plugin then adds the Bluetooth protection unless the user turned it off.
var onBluetooth atomic.Bool

// portSink is the sink whose active port tells speaker from headphones:
// the droid primary output where there is one, else the phone output.
func portSink() string {
	if _, ok := sinkByName("sink.primary_output"); ok {
		return "sink.primary_output"
	}
	return master()
}

const btPrefix = "sink.sfeq_bt_"

// btEqActive: an equalizer instance for Bluetooth headphones exists, so the
// policy routes media to the headphones and the speaker is not the output.
func btEqActive() bool {
	sinkCacheAt = time.Time{}
	for _, n := range sinks() {
		if strings.HasPrefix(n, btPrefix) {
			return true
		}
	}
	return false
}

var reActivePort = regexp.MustCompile(`(?m)^\s+Active Port: (\S+)`)

// checkOutput reads the active port of the droid sink and rewrites the
// plugin file when the speaker/headphone state changed. While the equalizer
// plays on Bluetooth headphones the speaker is not the output, whatever the
// droid sink's port says (it stays on the speaker then), so the speaker
// protection (a 120 Hz high-pass) stays off.
func checkOutput() {
	out, err := pactl("list", "sinks")
	spk := true
	bt := btEqActive()
	if bt {
		err = nil
		out = ""
		spk = false
	}
	if err == nil {
		for _, blk := range strings.Split(out, "Sink #") {
			if !strings.Contains(blk, "Name: "+portSink()+"\n") {
				continue
			}
			if m := reActivePort.FindStringSubmatch(blk); m != nil {
				p := strings.ToLower(m[1])
				spk = !(strings.Contains(p, "head") || strings.Contains(p, "wired") || strings.Contains(p, "usb") || strings.Contains(p, "line"))
			}
		}
	}
	if onSpeaker.Swap(spk) != spk || onBluetooth.Swap(bt) != bt {
		mu.Lock()
		s := cur
		mu.Unlock()
		if err := writeBands(s); err != nil {
			log.Printf("bands: %v", err)
		}
	}
}

// writeBands updates the plugin file in place.
var bandsMu sync.Mutex

func writeBands(s settings) error {
	bandsMu.Lock()
	defer bandsMu.Unlock()
	buf := make([]byte, 4*(2+nBands+6))
	en := float32(0)
	if s.Enabled {
		en = 1
	}
	vals := []float32{en, float32(clamp(s.Preamp, -12, 12))}
	for _, g := range s.Gains {
		vals = append(vals, float32(clamp(g, -12, 12)))
	}
	for _, a := range []float64{s.Width, s.Bass, s.Loudness} {
		vals = append(vals, float32(clamp(a, 0, 100)/100))
	}
	// the speaker protection always applies on the speaker
	spk, btp := float32(0), float32(0)
	if onSpeaker.Load() {
		spk = 1
	} else if onBluetooth.Load() && !s.NoBtProtect {
		btp = 1
	}
	vals = append(vals, spk, btp, callDuck(s))
	for i, v := range vals {
		binary.LittleEndian.PutUint32(buf[4*i:], math.Float32bits(v))
	}
	f, err := os.OpenFile(bandsPath, os.O_RDWR|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteAt(buf, 0) // never truncate: an older plugin still loaded has it mmapped
	return err
}

func save(s settings) error {
	b, err := json.MarshalIndent(s, "", "  ")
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

func (api) State() (string, *dbus.Error) {
	// pactl calls before taking mu, so a slow sound service cannot block Set
	active, msbc := sinkExists(), msbcLoaded()
	_, err := os.Stat(hdFlag)
	flag := err == nil
	bt := currentBtDevice()
	cm, cg := compatState()
	mu.Lock()
	defer mu.Unlock()
	if bt != nil {
		bt.Choice = cur.BtDevices[bt.Addr].Codec // as set now, also before the next check
	}
	st := struct {
		settings
		Active    bool `json:"active"`
		Speaker   bool `json:"speaker"`   // the phone's loudspeaker is the output (speaker protection always applies)
		Bluetooth bool `json:"bluetooth"` // a Bluetooth device is the output (Bluetooth protection applies unless turned off)
		// HD voice was switched on or off since the sound service started:
		// takes effect after a restart of the phone
		HDVoicePending bool `json:"hdVoicePending"`
		// HD voice is on but the audio chip refused bt_wbs: stays narrowband
		HDVoiceRefused bool `json:"hdVoiceRefused"`
		// no usable output on this device: the equalizer cannot work here
		Unsupported bool `json:"unsupported"`
		// installed after the sound service started: restart the phone
		Restart bool `json:"restart"`
		// an app call (Discord, ...) is running; the music level for app
		// calls, 0..100 % of the normal music volume
		AppCall        bool `json:"appCall"`
		CallMusicLevel int  `json:"callMusicLevel"`
		// the connected Bluetooth music device, if any
		BtDevice *btDeviceState `json:"btDevice,omitempty"`
		// compatibility mode: the equalizer's own stream is not in the
		// policy group "internal" on this phone, so no stream is routed
		// through it (CompatGroup: the group it got)
		Compat      bool   `json:"compat"`
		CompatGroup string `json:"compatGroup,omitempty"`
	}{cur, active, onSpeaker.Load(), onBluetooth.Load(), msbc != flag, cur.HDVoice && !flag && !msbc && hdRefused.Load(), unsupported.Load(), needsRestart.Load(), appCall.Load(), callLevel(cur), bt, cm, cg}
	b, _ := json.Marshal(st)
	return string(b), nil
}

func (api) Set(js string) *dbus.Error {
	var s settings
	if err := json.Unmarshal([]byte(js), &s); err != nil {
		return dbus.MakeFailedError(err)
	}
	s.Preamp = clamp(s.Preamp, -12, 12)
	for i := range s.Gains {
		s.Gains[i] = clamp(s.Gains[i], -12, 12)
	}
	s.Width, s.Bass, s.Loudness = clamp(s.Width, 0, 100), clamp(s.Bass, 0, 100), clamp(s.Loudness, 0, 100)
	mu.Lock()
	s.CallMusic = cur.CallMusic // only SetCallMusic changes it
	s.BtDevices = cur.BtDevices // only the service and SetBtDeviceCodec change it
	hdChanged := cur.HDVoice != s.HDVoice
	codecChanged := cur.BtCodec != s.BtCodec
	if codecChanged {
		s.BtDevices = withoutRefusals(s.BtDevices) // a new default: try every level again
	}
	cur = s
	mu.Unlock()
	if hdChanged {
		go applyHDFlag()
	}
	if codecChanged {
		resetBtCodecTries()
		go checkBtCodec()
	}
	if err := writeBands(s); err != nil {
		return dbus.MakeFailedError(err)
	}
	if err := save(s); err != nil {
		return dbus.MakeFailedError(err)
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

func pactl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := pactlCommand(ctx, args...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	return string(out), err
}

var (
	sinkCache   = map[string]string{} // index -> name
	sinkCacheAt time.Time
)

func sinks() map[string]string {
	if time.Since(sinkCacheAt) < 2*time.Second {
		return sinkCache
	}
	out, err := pactl("list", "short", "sinks")
	if err != nil {
		return sinkCache
	}
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 {
			m[f[0]] = f[1]
		}
	}
	sinkCache, sinkCacheAt = m, time.Now()
	return m
}

func sinkExists() bool {
	for _, n := range sinks() {
		if n == eqSink {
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
	out, err := pactl("list", "sink-inputs")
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
	mu.Lock()
	enabled := cur.Enabled
	mu.Unlock()
	// during an app call media goes through the equalizer sink even with
	// the equalizer off (the plugin then only applies the call level)
	release, reset := gate.step(enabled || appCall.Load())
	if release {
		log.Printf("equalizer off: moving the music back to the output")
		releaseStreams()
	}
	if reset {
		tracker.reset()
		clear(pausedEq)
	}
	if !gate.on {
		return
	}
	sinkCacheAt = time.Time{}
	sk := sinks()
	if !sinkExists() {
		return
	}
	ins := inputs()
	// check, don't assume: the policy rule must really have put the
	// equalizer's stream in the group "internal"
	if g, bad := eqPolicyProblem(ins); bad {
		if setCompat(true, g) {
			releaseStreams()
		}
		return
	}
	setCompat(false, "")
	// forget load failures of Bluetooth sinks that are gone
	present := map[string]bool{}
	for _, n := range sk {
		present[n] = true
	}
	for bt := range failedBt {
		if !present[bt] {
			delete(failedBt, bt)
		}
	}
	// one equalizer per Bluetooth sink
	eqFor := map[string]string{} // output sink index -> equalizer sink name
	if m, ok := sinkByName(master()); ok && !pausedEq[eqSink] {
		eqFor[m] = eqSink
	}
	loaded := false
	for idx, n := range sk {
		if !strings.HasPrefix(n, "bluez_sink.") {
			continue
		}
		e := btEqName(n)
		if pausedEq[e] {
			continue
		}
		if _, ok := sinkByName(e); !ok {
			if !loadBtEq(n, e) {
				continue
			}
			loaded = true
		}
		eqFor[idx] = e
	}
	if loaded {
		go checkOutput()
		ins = inputs() // the new instance's stream
		if g, bad := eqPolicyProblem(ins); bad {
			if setCompat(true, g) {
				releaseStreams()
			}
			return
		}
	}
	ids := map[string]bool{}
	now := time.Now()
	for _, in := range ins {
		ids[in.id] = true
		if isEqStream(in) || !eqGroups[in.props["policy.group"]] {
			continue
		}
		on := sk[in.sink]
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

// failedBt remembers Bluetooth sinks an equalizer could not be loaded for,
// so a failure is not retried on every event while that sink exists.
var failedBt = map[string]bool{}

// loadBtEq loads an equalizer instance on a Bluetooth sink, with the same
// plugin and stream name as the main one (so the policy rule applies), and
// never before the policy rule is known to be loaded.
func loadBtEq(bt, name string) bool {
	if failedBt[bt] || needsRestart.Load() || !policyRuleLoaded() {
		return false
	}
	args := loadArgs()
	if args == nil {
		return false
	}
	for i, a := range args {
		switch {
		case strings.HasPrefix(a, "sink_name="):
			args[i] = "sink_name=" + name
		case strings.HasPrefix(a, "sink_master="):
			args[i] = "sink_master=" + bt
		case strings.HasPrefix(a, "sink_properties="):
			args[i] = "sink_properties=device.description=Equalizer_(Bluetooth)"
		}
	}
	if _, err := pactl(append([]string{"load-module"}, args...)...); err != nil {
		log.Printf("load equalizer on %s: %v", bt, err)
		failedBt[bt] = true
		return false
	}
	log.Printf("equalizer loaded on %s", bt)
	sinkCacheAt = time.Time{}
	return true
}

// release moves every stream that plays through an equalizer to the output
// that equalizer plays on (used when the package is removed, so nothing
// goes silent; the equalizer sinks stay loaded until the sound service
// restarts or their Bluetooth sink goes away).
func release() {
	releaseHDVoice()
	releaseStreams()
}

// releaseStreams moves every stream that plays through an equalizer to
// the output that equalizer plays on. Equalizer streams stay where they are.
func releaseStreams() {
	out, err := pactl("list", "sinks")
	if err != nil {
		return
	}
	sk := parseSinks(out)
	var eqs []string
	for _, k := range sk {
		if isEqSinkName(k.name) {
			eqs = append(eqs, k.name)
		}
	}
	releaseFrom(sk, inputs(), eqs)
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
		f := strings.Fields(l)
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

// changedAt is the inode change time, which rpm cannot set back (it does
// set the modification time to the packaged one).
func changedAt(fi os.FileInfo) time.Time {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(int64(st.Ctim.Sec), int64(st.Ctim.Nsec))
	}
	return fi.ModTime()
}

// learnMaster sets the phone output to the master the equalizer sink was
// loaded with (its device.master_device property), unless that is a
// Bluetooth sink or the null sink it was moved to for a while.
func learnMaster() {
	out, err := pactl("list", "sinks")
	if err != nil {
		return
	}
	for _, blk := range strings.Split(out, "Sink #") {
		if !strings.Contains(blk, "Name: "+eqSink+"\n") {
			continue
		}
		if m := reMaster.FindStringSubmatch(blk); m != nil {
			n := m[1]
			if !strings.HasPrefix(n, "bluez_sink.") && n != "sink.null" {
				setMaster(n)
			}
		}
	}
}

var reMaster = regexp.MustCompile(`(?m)^\s+device\.master_device = "([^"]+)"`)

// detectMaster picks the device's main output when the default one does not
// exist: a known name first, then the first Android (droid) output that is
// not a special-purpose one. "" when there is none.
func detectMaster() string {
	out, err := pactl("list", "short", "sinks")
	if err != nil {
		return ""
	}
	type sk struct{ name, driver string }
	var all []sk
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) >= 3 {
			all = append(all, sk{f[1], f[2]})
		}
	}
	for _, want := range []string{defaultMaster, "sink.primary_output", "sink.primary"} {
		for _, k := range all {
			if k.name == want {
				return k.name
			}
		}
	}
	special := regexp.MustCompile(`(?i)fast|low_latency|voip|raw|offload|mmap|haptic|call|incall|hfp|usb`)
	for _, k := range all {
		if strings.Contains(k.driver, "droid") && strings.HasPrefix(k.name, "sink.") && !special.MatchString(k.name) {
			return k.name
		}
	}
	return ""
}

// lastLoadTry is the start time of the sound service ensureSink last tried
// to load the equalizer into.
var lastLoadTry time.Time

// policyFile is the policy rule that makes the equalizer's own stream
// "internal". The policy module reads it only when the sound service starts.
const policyFile = "/etc/pulse/xpolicy.conf.d/sfeq.conf"

// soundServiceStart is when the running sound service started (its pid
// file is written then), zero if unknown.
func soundServiceStart() time.Time {
	rt := os.Getenv("PULSE_RUNTIME_PATH")
	if rt == "" {
		rt = os.Getenv("XDG_RUNTIME_DIR")
		if rt == "" {
			rt = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
		}
		rt = filepath.Join(rt, "pulse")
	}
	if pid, err := os.Stat(filepath.Join(rt, "pid")); err == nil {
		return pid.ModTime()
	}
	return time.Time{}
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

// ensureSink makes sure the main equalizer sink exists, never unloading it.
//   - It exists: learn which output it plays on.
//   - The sound service started before the package was installed: it does
//     not know the policy rule yet, so nothing is loaded live (that can
//     silence or crash it on the next route change); the app asks for a
//     restart of the phone.
//   - It is missing although the sound service knows the rule (zz-sfeq.pa
//     failed, for example because this device has no sink.deep_buffer):
//     load it once on the default output, or on the detected main output.
func ensureSink() {
	sinkCacheAt = time.Time{}
	if sinkExists() {
		unsupported.Store(false)
		needsRestart.Store(false)
		learnMaster()
		return
	}
	if !policyRuleLoaded() {
		if !needsRestart.Swap(true) {
			log.Printf("installed after the sound service started: the equalizer starts after a restart of the phone")
		}
		return
	}
	needsRestart.Store(false)
	// one attempt per run of the sound service
	if st := soundServiceStart(); st.Equal(lastLoadTry) {
		return
	} else {
		lastLoadTry = st
	}
	args := loadArgs()
	if args == nil {
		return
	}
	m := defaultMaster
	if _, ok := sinkByName(defaultMaster); !ok {
		m = detectMaster()
		if m == "" {
			if !unsupported.Swap(true) {
				log.Printf("no usable phone output found: the equalizer cannot be loaded on this device")
			}
			return
		}
	}
	for i, a := range args {
		if strings.HasPrefix(a, "sink_master=") {
			args[i] = "sink_master=" + m
		}
	}
	if _, err := pactl(append([]string{"load-module"}, args...)...); err != nil {
		log.Printf("load %s on %s: %v", eqSink, m, err)
	} else {
		log.Printf("loaded %s on %s", eqSink, m)
		unsupported.Store(false)
		setMaster(m)
	}
	sinkCacheAt = time.Time{}
}

func sinkByName(name string) (string, bool) {
	for i, n := range sinks() {
		if n == name {
			return i, true
		}
	}
	return "", false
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
		resetRouting() // a (re)started sound service numbers its streams anew
		ensureSink()
		checkOutput()
		checkCallMusic()
		route()
		resetHDVoice()   // a (re)started sound service: the audio chip was reset too
		go applyHDFlag() // probe again if it failed while the sound service was down
		go checkHDVoice()
		go checkBtCodec()
		sc := bufio.NewScanner(out)
		pending := false
		tick := time.NewTimer(time.Hour)
		lines := make(chan string)
		go func() {
			for sc.Scan() {
				lines <- sc.Text()
			}
			close(lines)
		}()
	loop:
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					break loop
				}
				if strings.Contains(l, "'change' on sink #") || strings.Contains(l, "on card") ||
					strings.Contains(l, "'remove' on sink #") || strings.Contains(l, "'new' on sink #") {
					go checkOutput()
				}
				if strings.Contains(l, "on card") {
					go checkHDVoice()
					go checkBtCodec()
				}
				if strings.Contains(l, "sink-input") && (strings.Contains(l, "'new'") || strings.Contains(l, "'change'")) ||
					strings.Contains(l, "on sink #") && (strings.Contains(l, "'new'") || strings.Contains(l, "'remove'")) {
					if !pending {
						pending = true
						tick.Reset(150 * time.Millisecond)
					}
				}
			case <-tick.C:
				pending = false
				checkCallMusic() // first: route() follows a call with the equalizer off
				route()
			}
		}
		_ = cmd.Wait()
		sinkCacheAt = time.Time{}
		time.Sleep(2 * time.Second)
	}
}

func main() {
	log.SetFlags(0)
	if len(os.Args) > 1 && os.Args[1] == "--release" {
		release()
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Fatal(err)
	}
	if b, err := os.ReadFile(settingsPath); err == nil {
		_ = json.Unmarshal(b, &cur)
	}
	onSpeaker.Store(true)
	if err := writeBands(cur); err != nil {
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
		stopHDVoice()
		os.Exit(0)
	}()
	go func() {
		n := 0
		for range time.Tick(5 * time.Second) {
			watchdog()
			// safety net in case an event was missed; the move memory keeps
			// it from moving a stream the policy put back
			if n++; n%6 == 0 {
				if !sinkExists() {
					ensureSink()
				}
				route()
			}
		}
	}()
	watch()
}
