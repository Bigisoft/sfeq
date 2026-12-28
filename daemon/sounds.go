package main

// Every output keeps its own sound: the phone's speaker, wired (or USB)
// headphones and each Bluetooth device by address. A sound is the preamp,
// the bands, the preset, the user's own curve, the enhancer and, for a
// Bluetooth device, whether it is protected from too much bass.
//
// The plugin gets each one in a file of its own. "bands" always holds the
// phone's sound, also while a Bluetooth device plays, so it is right already
// when that device goes. An equalizer on a Bluetooth device is loaded with a
// label of its own (sfeq_bt1 ...), which makes the plugin read bands-bt1 ...;
// that file is written before the equalizer is loaded, so its first sample is
// right too. Only an equalizer without such a label (from a version before
// this one, or because all are taken) still shares "bands", which then holds
// that device's sound while it plays.
//
// The sound at the top of the settings is always the one of the output in
// use, so a version before this one finds a file it can work with.

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"maps"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	outSpeaker = "speaker"
	outWired   = "wired"
	btSlots    = 8 // the labels sfeq_bt1..sfeq_bt8 of the plugin
	slotLabel  = "sfeq_bt"
)

type sound struct {
	Preamp   float64          `json:"preamp"`
	Gains    [nBands]float64  `json:"gains"`
	Preset   string           `json:"preset"`
	Custom   *[nBands]float64 `json:"custom,omitempty"`
	Width    float64          `json:"width"`
	Bass     float64          `json:"bass"`
	Loudness float64          `json:"loudness"`
	Enhancer string           `json:"enhancer"`
	// the user turned the protection of this Bluetooth device off
	NoBtProtect bool `json:"noBtProtect,omitempty"`
}

func (s sound) clean() sound {
	s.Preamp = clamp(s.Preamp, -12, 12)
	for i := range s.Gains {
		s.Gains[i] = clamp(s.Gains[i], -12, 12)
	}
	if s.Custom != nil {
		c := *s.Custom // a copy: the sounds never share it
		for i := range c {
			c[i] = clamp(c[i], -12, 12)
		}
		s.Custom = &c
	}
	s.Width, s.Bass, s.Loudness = clamp(s.Width, 0, 100), clamp(s.Bass, 0, 100), clamp(s.Loudness, 0, 100)
	return s
}

func (s settings) sound() sound {
	return sound{s.Preamp, s.Gains, s.Preset, s.Custom, s.Width, s.Bass, s.Loudness, s.Enhancer, s.NoBtProtect}.clean()
}

func (s *settings) setSound(n sound) {
	n = n.clean()
	s.Preamp, s.Gains, s.Preset, s.Custom = n.Preamp, n.Gains, n.Preset, n.Custom
	s.Width, s.Bass, s.Loudness, s.Enhancer, s.NoBtProtect = n.Width, n.Bass, n.Loudness, n.Enhancer, n.NoBtProtect
}

// withSound returns the sounds with one replaced. The map is never changed in
// place, so copies of the settings taken earlier stay as they were.
func withSound(m map[string]sound, key string, s sound) map[string]sound {
	res := make(map[string]sound, len(m)+1)
	for k, v := range m {
		res[k] = v
	}
	res[key] = s
	return res
}

// migrateSounds gives every output known so far the one sound there was, so
// that nothing sounds different after the update.
func migrateSounds(s *settings) bool {
	if s.Sounds == nil {
		for k := range s.BtDevices {
			s.Sounds = withSound(s.Sounds, k, s.sound())
		}
	}
	changed := false
	for _, k := range []string{outSpeaker, outWired} {
		if _, ok := s.Sounds[k]; !ok {
			n := s.sound()
			n.NoBtProtect = false
			s.Sounds = withSound(s.Sounds, k, n)
			changed = true
		}
	}
	return changed
}

// forOlder sets what only a version before this one reads: it has one switch
// for the Bluetooth protection of all devices, off only if it is off for all.
func forOlder(s settings) settings {
	n, off := 0, 0
	for k, v := range s.Sounds {
		if isBtKey(k) {
			n++
			if v.NoBtProtect {
				off++
			}
		}
	}
	s.NoBtProtect = n > 0 && n == off
	return s
}

func isBtKey(k string) bool { return k != outSpeaker && k != outWired }

// ---------- which outputs there are ----------

// How a connected Bluetooth device's equalizer gets its values: from the
// file of its slot (1..btSlots), from the shared file, or there is none.
const (
	btShared = 0
	btNoEq   = -1
)

// outputs is what is connected; guarded by mu.
type outputs struct {
	phone  string         // outSpeaker or outWired: what the phone itself plays on
	active string         // the output in use
	bt     map[string]int // connected Bluetooth devices, and their slot
}

var outs = outputs{phone: outSpeaker, active: outSpeaker}

func (o outputs) equal(p outputs) bool {
	if o.phone != p.phone || o.active != p.active || len(o.bt) != len(p.bt) {
		return false
	}
	for k, v := range o.bt {
		if w, ok := p.bt[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// btKeyOf is the settings key of the device behind a Bluetooth sink or the
// equalizer on it, "" for other sinks.
func btKeyOf(sink string) string {
	d, ok := strings.CutPrefix(sink, "bluez_sink.")
	if ok {
		d, _, _ = strings.Cut(d, ".")
	} else if d, ok = strings.CutPrefix(btEqBase(sink), btPrefix); !ok {
		return ""
	}
	if a := cardAddr("bluez_card." + d); a != "" {
		return a
	}
	return "bluez_card." + d
}

// slotOf: the slot an equalizer was loaded with, 0 if it has none.
func slotOf(s sinkInfo) int {
	n, err := strconv.Atoi(strings.TrimPrefix(s.label, slotLabel))
	if err != nil || !strings.HasPrefix(s.label, slotLabel) || n < 1 || n > btSlots {
		return 0
	}
	return n
}

// withLoaded adds an equalizer that was just loaded to an older look at the
// sinks.
func withLoaded(sk []sinkInfo, name string, slot int) []sinkInfo {
	s := sinkInfo{name: name}
	if slot > 0 {
		s.label = slotLabel + strconv.Itoa(slot)
	}
	return append(slices.Clone(sk), s)
}

// leftOut is a copy of pausedEq for looks that do not wait for the routing.
var leftOut atomic.Pointer[map[string]bool]

// publishPaused; routeMu is held.
func publishPaused() {
	m := maps.Clone(pausedEq)
	leftOut.Store(&m)
}

// btOutputs finds the connected Bluetooth devices among the sinks. An
// equalizer that is left out after a stall (skip) does not count: the older
// one plays then.
func btOutputs(sk []sinkInfo, skip map[string]bool) map[string]int {
	res := map[string]int{}
	for _, s := range sk {
		k := btKeyOf(s.name)
		if k == "" {
			continue
		}
		n := btNoEq
		if strings.HasPrefix(s.name, btPrefix) && !skip[s.name] {
			n = slotOf(s)
		}
		if have, ok := res[k]; !ok || n > have {
			res[k] = n
		}
	}
	return res
}

// freeSlot is the slot for a new equalizer on a device: the one the device
// has already (an equalizer of an older revision), else one nobody uses; 0
// when all are taken.
func freeSlot(sk []sinkInfo, key string) int {
	used := map[int]bool{}
	for _, s := range sk {
		if n := slotOf(s); n > 0 {
			if btKeyOf(s.name) == key {
				return n
			}
			used[n] = true
		}
	}
	for n := 1; n <= btSlots; n++ {
		if !used[n] {
			return n
		}
	}
	return 0
}

var reActivePort = regexp.MustCompile(`(?m)^\s+Active Port: (\S+)`)

// phoneKey tells speaker from headphones by the active port of the
// phone's output: the droid primary output where there is one, else the
// phone output the equalizer plays on. Unknown counts as speaker, the safe
// side.
func phoneKey(out, master string) string {
	port := master
	if strings.Contains(out, "Name: sink.primary_output\n") {
		port = "sink.primary_output"
	}
	for _, blk := range strings.Split(out, "Sink #") {
		if !strings.Contains(blk, "Name: "+port+"\n") {
			continue
		}
		if m := reActivePort.FindStringSubmatch(blk); m != nil {
			p := strings.ToLower(m[1])
			if strings.Contains(p, "speaker") {
				return outSpeaker // also "speaker and headphones": the speaker plays
			}
			for _, w := range []string{"head", "wired", "usb", "line"} {
				if strings.Contains(p, w) {
					return outWired
				}
			}
		}
	}
	return outSpeaker
}

// pickActive picks the output in use. The policy sends media to a Bluetooth
// device as soon as there is one. Of several it is the one that plays, else
// the one so far, else the one whose quality is shown.
func pickActive(phone string, bt map[string]int, playing map[string]bool, was, shown string) string {
	if len(bt) == 0 {
		return phone
	}
	var keys []string
	for k := range bt {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if playing[was] && slices.Contains(keys, was) {
		return was
	}
	for _, k := range keys {
		if playing[k] {
			return k
		}
	}
	for _, k := range []string{was, shown} {
		if slices.Contains(keys, k) {
			return k
		}
	}
	return keys[0]
}

// playingOn: the Bluetooth devices media plays on.
func playingOn(sk []sinkInfo, ins []input) map[string]bool {
	key := map[string]string{}
	for _, s := range sk {
		key[s.idx] = btKeyOf(s.name)
	}
	res := map[string]bool{}
	for _, in := range ins {
		if k := key[in.sink]; k != "" && !in.corked && !isEqStream(in) && eqGroups[in.props["policy.group"]] {
			res[k] = true
		}
	}
	return res
}

var (
	outMu     sync.Mutex // one look at a time, so that the last one is the newest
	lookFails int
)

// checkOutput looks which outputs there are and which one is in use, and
// gives the plugin and the app the sound that belongs to it.
func checkOutput() {
	outMu.Lock()
	defer outMu.Unlock()
	out, err := looks.list("sinks")
	if err != nil {
		// once may be a busy moment; then the speaker, the safe side
		if lookFails++; lookFails == 1 {
			if err := writeSpeakerFlag(); err != nil {
				log.Printf("bands: %v", err)
			}
			time.AfterFunc(time.Second, checkOutput)
			return
		}
		mu.Lock()
		o := outs
		mu.Unlock()
		if len(o.bt) == 0 {
			o.phone, o.active = outSpeaker, outSpeaker
			setOutputs(o, false)
		}
		return
	}
	rewrite := lookFails > 0 // the speaker flag may have been set without need
	lookFails = 0
	sk := parseSinks(out)
	if slices.ContainsFunc(sk, func(s sinkInfo) bool { return btEqAlone(sk, s) }) {
		if insOut, err := looks.list("sink-inputs"); err == nil {
			sk = withoutSinks(sk, goneBtEqs(sk, parseInputs(insOut)))
		}
	}
	var skip map[string]bool
	if m := leftOut.Load(); m != nil {
		skip = *m
	}
	o := outputs{phone: phoneKey(out, master()), bt: btOutputs(sk, skip)}
	var playing map[string]bool
	if len(o.bt) > 1 {
		playing = playingOn(sk, inputs())
	}
	shown := ""
	if d := currentBtDevice(); d != nil {
		shown = d.Addr
	}
	mu.Lock()
	was := outs.active
	mu.Unlock()
	o.active = pickActive(o.phone, o.bt, playing, was, shown)
	setOutputs(o, rewrite)
	if len(o.bt) > 1 && was != o.active {
		go checkBtCodec() // the quality shown is the one of the output in use
	}
}

// severalBt: media may move from one Bluetooth device to another without any
// sink changing.
func severalBt() bool {
	mu.Lock()
	defer mu.Unlock()
	return len(outs.bt) > 1
}

// setOutputs takes over what is connected; rewrite: the plugin's files are
// written also when nothing changed.
func setOutputs(o outputs, rewrite bool) {
	mu.Lock()
	if outs.equal(o) {
		mu.Unlock()
		if rewrite {
			if err := writeSounds(); err != nil {
				log.Printf("bands: %v", err)
			}
		}
		return
	}
	for k := range o.bt {
		knowOutput(k)
	}
	moved := outs.active != o.active
	now := time.Now()
	for k := range outs.bt {
		if _, ok := o.bt[k]; !ok {
			tellGone(k, btCame[k], now)
			delete(btCame, k)
		}
	}
	for k := range o.bt {
		if _, ok := outs.bt[k]; !ok {
			btCame[k] = now
		}
	}
	outs = o
	cur.setSound(cur.Sounds[o.active])
	mu.Unlock()
	if err := writeSounds(); err != nil {
		log.Printf("bands: %v", err)
	}
	if err := save(); err != nil {
		log.Printf("settings: %v", err)
	}
	if moved {
		kind := o.active
		if isBtKey(kind) {
			kind = "a Bluetooth device" // no address in the log
		}
		log.Printf("output in use: %s", kind)
	}
	outputChanged()
}

// btCame: when the output of a Bluetooth device appeared. mu is held.
var btCame = map[string]time.Time{}

// goneTold: BlueZ needs a moment to say why a connection ended.
const goneTold = 2 * time.Second

// tellGone notes in the log what became of a device whose output is gone: did
// its connection end, and through whom, or only its music channel. Replaced in
// tests.
var tellGone = func(key string, came, now time.Time) {
	source := bluez
	time.AfterFunc(goneTold, func() {
		info, err := source.lookup(key)
		t := goneText(now.Sub(came), info, err, liveBluez.dropped(key, came))
		mu.Lock()
		if _, back := outs.bt[key]; back {
			t += ", the output is back" // as after a change of the quality
		}
		mu.Unlock()
		log.Print(t)
	})
}

// goneText has no address or name of the device.
func goneText(there time.Duration, info btDeviceInfo, err error, reason string) string {
	t := fmt.Sprintf("the output of a Bluetooth device is gone after %v; ", there.Round(time.Second))
	if err != nil {
		return t + "BlueZ does not say more"
	}
	t += map[bool]string{true: "connected", false: "not connected"}[info.connected]
	t += ", music channel " + cmp.Or(info.transport, "none")
	if reason != "" {
		t += ", the connection ended: " + strings.TrimPrefix(reason, "org.bluez.Reason.")
	}
	return t
}

// knowOutput gives a Bluetooth device that is new the sound in use now. It
// starts protected whatever the other devices have: turning the protection
// off for a big speaker says nothing about small earbuds. mu is held.
func knowOutput(key string) {
	if _, ok := cur.Sounds[key]; ok {
		return
	}
	n := cur.sound()
	n.NoBtProtect = false
	cur.Sounds = withSound(cur.Sounds, key, n)
}

// outputChanged tells the app that the output in use, what is connected or a
// name changed.
func outputChanged() {
	if busConn != nil {
		_ = busConn.Emit("/org/sfeq", "org.sfeq.OutputChanged")
	}
}

// ---------- the plugin's files ----------

var bandsMu sync.Mutex

func slotPath(n int) string { return bandsPath + "-bt" + strconv.Itoa(n) }

// outputNumber tells the plugin that a file now belongs to another output;
// it then changes over with a short fade instead of a click.
func outputNumber(key string) float32 {
	switch key {
	case outSpeaker:
		return 1
	case outWired:
		return 2
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return float32(3 + h.Sum32()%1000000) // exact in a float
}

// bandValues is what the plugin gets for an output.
func bandValues(s settings, key string) []float32 {
	n := s.Sounds[key].clean()
	en := float32(0)
	if s.Enabled {
		en = 1
	}
	vals := []float32{en, float32(n.Preamp)}
	for _, g := range n.Gains {
		vals = append(vals, float32(g))
	}
	vals = append(vals, float32(n.Width/100), float32(n.Bass/100), float32(n.Loudness/100))
	// the speaker protection always applies on the speaker
	spk, btp := float32(0), float32(0)
	switch {
	case key == outSpeaker:
		spk = 1
	case isBtKey(key) && !n.NoBtProtect:
		btp = 1
	}
	return append(vals, spk, btp, callDuck(s), outputNumber(key))
}

// writeValues updates a plugin file in place; bandsMu is held.
func writeValues(path string, vals []float32) error {
	buf := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.LittleEndian.PutUint32(buf[4*i:], math.Float32bits(v))
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteAt(buf, 0) // never truncate: an older plugin still loaded has it mmapped
	return err
}

// writeSounds writes the files of all outputs that are connected, as the
// settings are now.
func writeSounds() error {
	bandsMu.Lock()
	defer bandsMu.Unlock()
	mu.Lock()
	s, o := cur, outs
	mu.Unlock()
	main := o.phone
	if n, ok := o.bt[o.active]; ok && n == btShared {
		main = o.active
	}
	err := writeValues(bandsPath, bandValues(s, main))
	for k, n := range o.bt {
		if n > 0 {
			err = errors.Join(err, writeValues(slotPath(n), bandValues(s, k)))
		}
	}
	return err
}

// writeSpeakerFlag protects the speaker at once while it is not known whether
// the phone plays on it: the headphones may just have been pulled out.
func writeSpeakerFlag() error {
	bandsMu.Lock()
	defer bandsMu.Unlock()
	mu.Lock()
	s, o := cur, outs
	mu.Unlock()
	if len(o.bt) > 0 {
		return nil
	}
	vals := bandValues(s, o.phone)
	vals[15] = 1
	return writeValues(bandsPath, vals)
}

// prepareSlot writes the file of a slot for an equalizer about to be loaded.
func prepareSlot(n int, key string) error {
	bandsMu.Lock()
	defer bandsMu.Unlock()
	mu.Lock()
	knowOutput(key)
	bt := map[string]int{}
	for k, have := range outs.bt {
		if have == n && k != key {
			have = btNoEq // it is gone, the slot is not its own any more
		}
		bt[k] = have
	}
	outs.bt = bt
	s := cur
	mu.Unlock()
	return writeValues(slotPath(n), bandValues(s, key))
}

// dropSlots removes the files of the slots when the service ends: without
// them the plugin reads "bands", the only file a version before this one
// writes.
func dropSlots() {
	bandsMu.Lock()
	defer bandsMu.Unlock()
	for n := 1; n <= btSlots; n++ {
		_ = os.Remove(slotPath(n))
	}
}

// ---------- D-Bus API ----------

// outputState is one output in State.
type outputState struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"` // speaker, wired or bluetooth
	Name      string `json:"name"` // of a Bluetooth device, "" when not known yet
	Connected bool   `json:"connected"`
	// a Bluetooth device that is connected, but the music goes elsewhere
	Linked bool `json:"linked,omitempty"`
	// of a connected Bluetooth device, as far as it is known (battery.go)
	Battery []batteryLevel `json:"battery,omitempty"`
	sound
}

// outputStates lists the outputs that have a sound: the phone's, then the
// Bluetooth devices by name.
func outputStates(s settings, o outputs, batt map[string][]batteryLevel) []outputState {
	res := []outputState{
		{Key: outSpeaker, Kind: outSpeaker, Connected: true, sound: s.Sounds[outSpeaker]},
		{Key: outWired, Kind: outWired, Connected: o.phone == outWired, sound: s.Sounds[outWired]},
	}
	var bt []outputState
	for k, n := range s.Sounds {
		if isBtKey(k) {
			_, there := o.bt[k]
			st := outputState{Key: k, Kind: "bluetooth", Name: s.BtDevices[k].Name, Connected: there, sound: n}
			if there {
				st.Battery = batt[k] // BlueZ may tell a little later that it is gone
			}
			bt = append(bt, st)
		}
	}
	sort.Slice(bt, func(i, j int) bool {
		if bt[i].Name != bt[j].Name {
			return bt[i].Name < bt[j].Name
		}
		return bt[i].Key < bt[j].Key
	})
	return append(res, bt...)
}

var errNoOutput = errors.New("no such output")

// SetSound changes the sound of one output, connected or not: a JSON object
// with the fields of a sound; those left out stay as they are.
func (api) SetSound(key, js string) *dbus.Error {
	mu.Lock()
	n, ok := cur.Sounds[key]
	if !ok {
		mu.Unlock()
		return dbus.MakeFailedError(errNoOutput)
	}
	n = n.clean()
	if err := json.Unmarshal([]byte(js), &n); err != nil {
		mu.Unlock()
		return dbus.MakeFailedError(err)
	}
	cur.Sounds = withSound(cur.Sounds, key, n.clean())
	if key == outs.active {
		cur.setSound(n)
	}
	mu.Unlock()
	return storeSounds()
}

// ForgetSound removes the sound of a Bluetooth device that is not
// connected. When it connects again it starts like a new one.
func (api) ForgetSound(key string) *dbus.Error {
	mu.Lock()
	_, there := outs.bt[key]
	if _, ok := cur.Sounds[key]; !ok || !isBtKey(key) || there {
		mu.Unlock()
		return dbus.MakeFailedError(errNoOutput)
	}
	m := map[string]sound{}
	for k, v := range cur.Sounds {
		if k != key {
			m[k] = v
		}
	}
	cur.Sounds = m
	mu.Unlock()
	return storeSounds()
}

func storeSounds() *dbus.Error {
	if err := errors.Join(writeSounds(), save()); err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}
