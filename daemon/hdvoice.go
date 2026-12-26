package main

// Bluetooth HD voice: wideband speech (mSBC, 16 kHz) for calls on
// Bluetooth headphones instead of narrowband (CVSD, 8 kHz).
//
// Two parts must agree. PulseAudio's module-bluez5-discover offers mSBC to
// ofono only with enable_msbc=true (Sailfish loads it with false), and the
// audio chip must be told with the HAL parameter bt_wbs=on, or it decodes
// the mSBC link as CVSD and plays a buzz. Nothing on Sailfish sends bt_wbs,
// so this service does: when a Bluetooth card enters call mode it asks the
// card which codec the headphones agreed to and sets bt_wbs to match; when
// the call ends it sets bt_wbs=off.
//
// HD voice is off by default (a phone whose audio chip ignores bt_wbs would
// buzz in every Bluetooth call). enable_msbc is chosen when the sound
// service starts, by a file that exists only while HD voice is on; what is in
// it and who writes it says internal/hdvoice. It is asked for when the user
// turns HD voice on and the audio chip accepted a bt_wbs probe, and taken
// away when the user turns it off and on package erase; it survives stops and
// restarts, because the sound service starts before this service. The
// module is never reloaded live: unloading module-bluez5-discover crashes
// this PulseAudio.

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sfeq/internal/forget"
	"sfeq/internal/hdvoice"
)

var hd struct {
	sync.Mutex
	// last bt_wbs the audio chip accepted: "on", "off", or "" when unknown
	// (start, sound service restart)
	wbs     string
	retries int // codec answer still pending for the call in progress
	// a send failed: no more tries until the service restarts or the HD
	// voice setting changes (a phone without the passthrough would fail
	// on every card event)
	failed bool
}

// halSend is halParam, replaced in tests.
var halSend = halParam

// halParam sends one key=value to the audio HAL through PulseAudio's
// private D-Bus passthrough.
func halParam(kv string) error {
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		rt = "/run/user/100000"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dbus-send", "--print-reply", "--reply-timeout=3000",
		"--address=unix:path="+rt+"/pulse/dbus-socket",
		"--type=method_call", "/org/sailfishos/audiosystempassthrough",
		"org.SailfishOS.AudioSystemPassthrough.set_parameters", "string:"+kv)
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}

var reCardBlock = regexp.MustCompile(`(?m)^\s+Name: (bluez_card\.\S+)\n(?s:.*?)^\s+Active Profile: (\S+)`)

// btCallCard returns the Bluetooth card that is in call mode, if any.
func btCallCard() string {
	out, err := looks.list("cards")
	if err != nil {
		return ""
	}
	for _, blk := range strings.Split(out, "Card #") {
		if m := reCardBlock.FindStringSubmatch(blk); m != nil {
			if m[2] == "handsfree_head_unit" || m[2] == "headset_head_unit" {
				return m[1]
			}
		}
	}
	return ""
}

// setWBS tells the audio chip; with hd held.
func setWBS(v string) {
	if hd.wbs == v || hd.failed {
		return
	}
	if err := halSend("bt_wbs=" + v); err != nil {
		log.Printf("hd voice: bt_wbs=%s: %v (not trying again until the setting changes)", v, err)
		hd.wbs = ""
		hd.failed = true
		return
	}
	hd.wbs = v
	log.Printf("hd voice: bt_wbs=%s", v)
}

// resetHDVoice: the sound service (and with it the audio chip) restarted,
// what it was told is unknown.
func resetHDVoice() {
	hd.Lock()
	hd.wbs = ""
	hd.Unlock()
}

// resetHDFailure: the HD voice setting changed, sending may work now.
func resetHDFailure() {
	hd.Lock()
	hd.failed = false
	hd.Unlock()
}

// wbsDecide says what to tell the audio chip: "on", "off", "" for nothing
// or "wait" (the codec is not known yet). bt_wbs only matters while the
// running sound service offers mSBC (HD voice on, msbc) and a Bluetooth
// call is active (inCall); otherwise the chip stays as the sound service
// left it (narrowband), except that it is switched back off after this
// service turned it on (last is what the chip last accepted).
func wbsDecide(msbc, inCall bool, codec, last string) string {
	if !msbc || !inCall {
		if last == "on" {
			return "off"
		}
		return ""
	}
	switch {
	case strings.EqualFold(codec, "mSBC"):
		if last == "on" {
			return ""
		}
		return "on"
	case codec != "":
		if last == "off" {
			return ""
		}
		return "off"
	}
	return "wait"
}

// checkHDVoice runs on every card event: during a Bluetooth call with HD
// voice offered it sets bt_wbs to match the codec the headphones agreed
// to; after such a call it switches it back off.
func checkHDVoice() {
	hd.Lock()
	defer hd.Unlock()
	card := btCallCard()
	if card == "" || !msbcLoaded() {
		hd.retries = 0
		if v := wbsDecide(false, false, "", hd.wbs); v != "" {
			setWBS(v)
		}
		return
	}
	// the codec is known once the audio link is set up, right after the
	// profile change
	codec := ""
	for i := 0; i < 5 && codec == ""; i++ {
		out, err := pactl("send-message", "/card/"+card+"/bluez", "get-codec")
		if err == nil {
			codec = strings.Trim(strings.TrimSpace(out), `"`)
		}
		if codec == "" {
			time.Sleep(50 * time.Millisecond)
		}
	}
	switch v := wbsDecide(true, true, codec, hd.wbs); {
	case v == "on" || v == "off":
		hd.retries = 0
		setWBS(v)
	case v == "":
		hd.retries = 0
	case hd.retries < 20:
		// not known yet: leave the chip as it is and ask again soon
		hd.retries++
		time.AfterFunc(250*time.Millisecond, checkHDVoice)
	default:
		log.Printf("hd voice: no codec answer for %s", card)
	}
}

var (
	hdFlag   = hdvoice.File
	hdSystem = hdvoice.SystemPA
	hdAskDir = forget.RequestDir
	hdOld    = filepath.Join(dir, "hdvoice") // of versions before 1.7.0
)

// hdRefused: the last bt_wbs probe failed
var hdRefused atomic.Bool

// hdWanted: the user's choice (off by default)
func hdWanted() bool {
	mu.Lock()
	defer mu.Unlock()
	return cur.HDVoice
}

// hdMissing: HD voice cannot be switched on here: the phone's start file for
// the sound is built in another way, or the helper does not answer.
var hdMissing atomic.Bool

// hdContent is what the file has to be on this phone, false: see hdMissing.
func hdContent() (string, bool) {
	b, err := os.ReadFile(hdSystem)
	if err != nil {
		return "", false
	}
	return hdvoice.Content(string(b))
}

const hdAnswer = 10 * time.Second

// askHelper asks the root helper and says whether it did it.
func askHelper(name string, done func() bool) bool {
	req := filepath.Join(hdAskDir, name)
	w, err := os.OpenFile(req, os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return false
	}
	w.Close()
	for i, end := 0, time.Now().Add(hdAnswer); time.Now().Before(end); i++ {
		if done() {
			return true
		}
		if i%20 == 19 {
			touchRequest(req)
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = os.Remove(req)
	return done()
}

var hdApply sync.Mutex

// applyHDFlag keeps the file in step with the user's choice; it takes effect
// at the next start of the sound service. It is only asked for when the audio
// chip accepts bt_wbs: one that does not would buzz.
func applyHDFlag() {
	hdApply.Lock()
	defer hdApply.Unlock()
	_ = os.Remove(hdOld)
	gone := func() bool { _, err := os.Stat(hdFlag); return os.IsNotExist(err) }
	want, ok := hdContent()
	hdMissing.Store(!ok)
	if !hdWanted() || !ok {
		if !gone() && !askHelper(hdvoice.Off, gone) {
			log.Printf("hd voice: the helper that switches it off does not answer")
		}
		return
	}
	right := func() bool { b, err := os.ReadFile(hdFlag); return err == nil && string(b) == want }
	if right() {
		return
	}
	hd.Lock()
	inCall := btCallCard() != ""
	var err error
	if !inCall {
		err = halSend("bt_wbs=off")
		if err == nil {
			hd.wbs = "off"
		}
	}
	hd.Unlock()
	if inCall {
		time.AfterFunc(10*time.Second, applyHDFlag) // probe after the call
		return
	}
	hdRefused.Store(err != nil)
	if err != nil {
		log.Printf("hd voice: the audio chip does not take bt_wbs (%v): staying narrowband", err)
		return
	}
	if !askHelper(hdvoice.On, right) {
		hdMissing.Store(true)
		log.Printf("hd voice: the helper that switches it on does not answer")
	}
}

// hdState is what State says: pending until the next start of the sound
// service, missing on this phone.
func hdState(msbc bool, fileSince, soundSince time.Time) (pending, missing bool) {
	on := !fileSince.IsZero()
	if on && !msbc && !soundSince.IsZero() && soundSince.After(fileSince) {
		return false, true // it was there at the start and changed nothing
	}
	return msbc != on, hdMissing.Load()
}

// msbcLoaded: the running sound service offers mSBC; as before when it does
// not answer.
func msbcLoaded() bool {
	return offersMSBC(looks.last("modules"))
}

var reDiscover = regexp.MustCompile(`(?m)^\s+Name: module-bluez5-discover\n\s+Argument: (.*)$`)

// offersMSBC reads `pactl list modules`.
func offersMSBC(modules string) bool {
	m := reDiscover.FindStringSubmatch(modules)
	return m != nil && strings.Contains(m[1], "enable_msbc=true")
}

// stopHDVoice, when the service stops: audio chip back to narrowband if
// this service turned it on, unless a call is using it. The flag stays
// (see the top of this file).
func stopHDVoice() {
	hd.Lock()
	defer hd.Unlock()
	if hd.wbs == "on" && btCallCard() == "" {
		setWBS("off")
	}
}

// releaseHDVoice, for --release (package erase): no mSBC at the next sound
// start. A separate process does not know what the chip was told, so it
// switches it off once if HD voice was in use (the flag existed).
func releaseHDVoice() {
	_, err := os.Stat(hdFlag) // the package takes the file away
	used := err == nil
	_ = os.Remove(hdOld)
	hd.Lock()
	defer hd.Unlock()
	if used && btCallCard() == "" {
		hd.wbs = ""
		setWBS("off")
	}
}
