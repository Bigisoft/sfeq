package main

// A stream without an output ends the sound service.
//
// When the audio policy sends music to an output that is not there, as with
// Bluetooth headphones whose music profile fails to start, the music streams
// stay without one, and the sound service ends as soon as a player asks for
// its position. module-sfeq-guard (guard/) puts such streams back.
//
// It is a part of the sound service then and knows its inner structs, so:
//   - it is loaded only into the very build of the sound service it was
//     compared with (guardServers), told by the file the running process has
//     mapped, not by a version;
//   - it is loaded from here and never from a start file, so it can never keep
//     the sound service from starting;
//   - if the sound service ended by itself soon after it was loaded, it is not
//     loaded again until this module or the sound service is another one;
//   - it is loaded once per run of the sound service: who unloads it by hand
//     (pactl unload-module module-sfeq-guard) is rid of it until the next one.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// guardServers: checksum of libpulsecore -> package, see guard/servers.
var guardServers = map[string]string{
	"27a55595305eb402cf5b053744804bfc84039aa7054dc758266c2fef0f054d31": "17.0+git1-1.12.1.jolla", // Sailfish OS 5.1
	"5eb9d3dc9f8b00eceeacc1f0a6575a85a30aa822adbf21679189c0f724b9e12f": "17.0+git2-1.13.1.jolla", // Sailfish OS 5.2
	"ef5c73c74e9912cf53a5170f18e192d811416327c04ad96d5dfe1470d51b70f2": "17.0+git2-1.13.3.jolla", // Sailfish OS 5.3
}

const (
	guardModule = "module-sfeq-guard"
	guardFile   = "/usr/lib64/pulse-17.0/modules/" + guardModule + ".so"
	guardSoon   = 10 * time.Minute // an end of the sound service so soon after loading counts against it
	guardEnds   = 3                // so many runs in a row that ended by themselves do too, however long they were
	guardTries  = 3                // of loading it in one run, when that is not confirmed
	guardUnsure = 5                // so many in a row that seem to be for the user do too
	// Given up, it is tried again after the next start of the phone: the sound
	// service may have ended for another reason. So many times, then not again.
	guardStrikes = 3
	guardFine    = 24 * time.Hour // a run this long takes them back
	guardGives   = 6              // so many tries, half a minute apart, before the app is told that it is not there
)

// guardRev is the checksum of the module's source, set at build time.
var guardRev = ""

// guardState is what is remembered of the last time it was loaded.
type guardState struct {
	Rev      string    `json:"rev"`
	Server   string    `json:"server"`
	Boot     string    `json:"boot"`
	Run      time.Time `json:"run"`      // start of the sound service it was loaded into
	Loaded   time.Time `json:"loaded"`   // when
	Restarts int       `json:"restarts"` // how often systemd had started it again by itself, -1: not known
	OK       bool      `json:"ok"`       // it was there
	Tries    int       `json:"tries"`
	Ends     int       `json:"ends,omitempty"`   // runs in a row that ended by themselves
	Unsure   int       `json:"unsure,omitempty"` // ends soon after loading, but not by themselves as far as is known
	Bad      bool      `json:"bad,omitempty"`
	Strikes  int       `json:"strikes,omitempty"` // how often it was given up
}

// givenUp: not again with this sound service, or not before the next start of
// the phone.
func (s guardState) givenUp(boot string) (now, forGood bool) {
	return s.Bad && (s.Boot == boot || s.Strikes >= guardStrikes), s.Bad && s.Strikes >= guardStrikes
}

var errReplaced = errors.New("its file was replaced")

type guardOps struct {
	pactl    func(args ...string) (string, error)
	server   func() (string, error)    // checksum of the running sound service
	run      func() time.Time          // its start
	restarts func() (int, error)       // systemd's own starts of it
	boot     func() string             // id of this start of the phone
	read     func() (guardState, bool) // false: nothing remembered
	write    func(guardState) error
	now      func() time.Time
	rev      string                     // of the installed module, "": there is none
	again    func()                     // it may work out in a while
	gaveUp   func(forGood bool)         // this sound service ended too often or too soon with it
	ready    func(modules string) error // nil: no stream is without an output; the module only knows those it sees taken off
}

func (o guardOps) given(forGood bool) {
	if o.gaveUp != nil {
		o.gaveUp(forGood)
	}
}

// later: say, and try again.
func (o guardOps) later(say string) string {
	if o.again != nil {
		o.again()
	}
	return say
}

// guardLoaded: is it there, and which one, from `pactl list modules`.
func guardLoaded(modules string) (rev string, ok bool) {
	for _, blk := range strings.Split(modules, "Module #") {
		if !strings.Contains(blk, "\tName: "+guardModule+"\n") {
			continue
		}
		if m := regexp.MustCompile(`(?m)^\s+Argument: .*\brev=(\w+)`).FindStringSubmatch(blk); m != nil {
			rev = m[1]
		}
		return rev, true
	}
	return "", false
}

// ended: whether the sound service it was loaded into ended soon after, and
// whether by itself. A restart for the user makes systemd count from 0, which
// can also hide an end before it, so those are not trusted without limit.
// What is not known counts against it only when it was soon.
func (s guardState) ended(run time.Time, restarts int, restartsErr error) (soon, itself bool) {
	soon = run.Sub(s.Loaded) < guardSoon
	if restartsErr != nil || s.Restarts < 0 {
		return soon, soon
	}
	return soon, restarts > s.Restarts
}

// keepGuard loads or unloads it. It returns what there is to say, "" if
// nothing.
func keepGuard(o guardOps, want bool) string {
	mods, err := o.pactl("list", "modules")
	if err != nil {
		return o.later("")
	}
	have, loaded := guardLoaded(mods)
	unload := func() error {
		_, err := o.pactl("unload-module", guardModule)
		return err
	}
	if !want {
		if !loaded {
			return ""
		}
		if err := unload(); err != nil {
			return fmt.Sprintf("cannot unload it: %v", err)
		}
		if st, ok := o.read(); ok { // not by hand: it may come back in this run
			st.Run = time.Time{}
			_ = o.write(st)
		}
		return "unloaded"
	}
	if loaded && have == o.rev {
		if st, ok := o.read(); ok && !st.OK { // the answer had not come in time
			st.OK = true
			_ = o.write(st)
		}
		return ""
	}
	if loaded { // from before an update
		if err := unload(); err != nil {
			return fmt.Sprintf("cannot unload the old one: %v", err)
		}
	}
	if o.rev == "" {
		return ""
	}
	sum, err := o.server()
	if errors.Is(err, errReplaced) { // until its next start
		return "not loaded, the sound service was updated and waits for its next start"
	} else if err != nil {
		return o.later(fmt.Sprintf("not loaded, the running sound service cannot be told: %v", err))
	}
	pkg := guardServers[sum]
	if pkg == "" {
		return "not loaded, it was not made for this sound service"
	}
	run := o.run()
	if run.IsZero() {
		return o.later("not loaded, the start of the sound service is not known")
	}
	restarts, rerr := o.restarts()
	if rerr != nil {
		restarts = -1
	}
	next := guardState{Rev: o.rev, Server: sum, Boot: o.boot(), Run: run, Restarts: restarts}
	st, known := o.read()
	if known && st.Rev == o.rev && st.Server == sum {
		if bad, forGood := st.givenUp(o.boot()); bad {
			o.given(forGood)
			return "not loaded, the sound service ended too often or too soon with it"
		}
		if next.Strikes = st.Strikes; !st.Bad && run.Sub(st.Loaded) > guardFine {
			next.Strikes = 0
		}
		if st.Boot == o.boot() {
			soon, itself := false, false
			switch {
			case st.Run.IsZero(): // the service unloaded it
			case st.Run.Equal(run):
				if st.OK || st.Tries >= guardTries {
					return "" // unloaded by hand, or it is not taken
				}
				next.Tries, next.Ends, next.Unsure = st.Tries, st.Ends, st.Unsure
			default:
				soon, itself = st.ended(run, restarts, rerr)
				if itself {
					next.Ends = st.Ends + 1
				} else if soon {
					next.Ends, next.Unsure = st.Ends, st.Unsure+1
				}
			}
			if soon && itself || next.Ends >= guardEnds || next.Unsure >= guardUnsure {
				st.Bad, st.Strikes = true, next.Strikes+1
				if err := o.write(st); err != nil {
					log.Printf("guard: %v", err)
				}
				o.given(st.Strikes >= guardStrikes)
				return "not loaded, the sound service ended too often or too soon with it"
			}
		}
	}
	if o.ready != nil {
		if err := o.ready(mods); err != nil {
			return o.later(fmt.Sprintf("not loaded yet: %v", err))
		}
	}
	// noted before: it may end the sound service at once
	next.Loaded, next.Tries = o.now(), next.Tries+1
	if err := o.write(next); err != nil {
		return fmt.Sprintf("not loaded, that cannot be noted: %v", err)
	}
	if again, err := o.server(); err != nil || again != sum || !o.run().Equal(run) {
		return o.later("not loaded, the sound service is just starting anew")
	}
	if _, err := o.pactl("load-module", guardModule, "rev="+o.rev); err != nil {
		return o.later(fmt.Sprintf("the sound service does not take it: %v", err))
	}
	next.OK = true
	if err := o.write(next); err != nil {
		log.Printf("guard: %v", err)
	}
	return "loaded, for pulseaudio " + pkg
}

// ---------- live ----------

var (
	guardMu    sync.Mutex
	guardSaid  string
	guardAgain atomic.Bool // the regular look tries again
	guardLater atomic.Bool // given up, but only until the phone starts again
	guardAsked atomic.Bool
	serving    atomic.Bool // this is the service, not sfeq --diag or --release: only that one loads it
	guardWaits int         // tries in a row that did not settle it
	guardPath  = filepath.Join(dir, "guard.json")
	// replaced in tests
	checkGuard = func() { guardNow(true) }
)

func guardNow(want bool) {
	guardMu.Lock()
	defer guardMu.Unlock()
	guardAgain.Store(false)
	guardLater.Store(false)
	if s := keepGuard(liveGuardOps(), want); s != "" && s != guardSaid {
		guardSaid = s
		log.Printf("guard: %s", s)
	}
	if mods, err := looks.list("modules"); err == nil {
		_, there := guardLoaded(mods)
		if guardWaits++; there || !guardAgain.Load() {
			guardWaits = 0
		}
		// not lifted before the module is there
		setLimited(want && !there && (limited.Load() || !guardAgain.Load() || guardWaits >= guardGives))
	}
}

// guardMissing: a question about the streams was refused. Somebody may have
// unloaded the module; then it is said.
func guardMissing() {
	if serving.Load() && !limited.Load() && !guardAgain.Load() && guardAsked.CompareAndSwap(false, true) {
		go func() {
			defer guardAsked.Store(false)
			checkGuard()
		}()
	}
}

func setLimited(on bool) {
	if limited.Swap(on) == on {
		return
	}
	limitedChanged(on)
}

// replaced in tests
var limitedChanged = func(on bool) {
	if on {
		log.Printf("no stream is listed or moved in this sound service: Bluetooth has no equalizer, and nothing is done for app calls")
		callEnded() // nobody can tell when it ends
	}
	sweepAgain.Store(true)
	beside(checkBtCodec)
}

func liveGuardOps() guardOps {
	rev := guardRev
	if _, err := os.Stat(guardFile); err != nil {
		rev = ""
	}
	return guardOps{
		pactl:    looks.pactl,
		server:   runningSoundService,
		run:      soundServiceStart,
		restarts: soundRestarts,
		boot: func() string {
			b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
			return strings.TrimSpace(string(b))
		},
		read: func() (st guardState, ok bool) {
			b, err := os.ReadFile(guardPath)
			return st, err == nil && json.Unmarshal(b, &st) == nil
		},
		write: func(st guardState) error {
			b, err := json.Marshal(st)
			if err != nil {
				return err
			}
			tmp := guardPath + ".new"
			if err := os.WriteFile(tmp, b, 0600); err != nil {
				return err
			}
			return os.Rename(tmp, guardPath)
		},
		now:    time.Now,
		rev:    rev,
		again:  func() { guardAgain.Store(true) },
		gaveUp: func(forGood bool) { guardLater.Store(!forGood) },
		ready:  routeWithOutput,
	}
}

func soundRestarts() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "pulseaudio.service", "-p", "NRestarts").Output()
	if err != nil {
		return 0, err
	}
	_, n, _ := strings.Cut(strings.TrimSpace(string(out)), "=")
	return strconv.Atoi(n)
}

// runningSoundService is the checksum of the libpulsecore that the running
// sound service has mapped: not the one of an update that waits for its next
// start.
func runningSoundService() (string, error) {
	pid, err := os.ReadFile(filepath.Join(pulseRuntime(), "pid"))
	if err != nil {
		return "", err
	}
	proc := filepath.Join("/proc", strings.TrimSpace(string(pid)))
	maps, err := os.ReadFile(filepath.Join(proc, "maps"))
	if err != nil {
		return "", err
	}
	path, inode, err := mappedCore(string(maps))
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if n, ok := inodeOf(fi); !ok || n != inode {
		return "", errReplaced
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// mappedCore finds the one libpulsecore in /proc/PID/maps.
func mappedCore(maps string) (path string, inode uint64, err error) {
	for _, l := range strings.Split(maps, "\n") {
		f := strings.Fields(l)
		if len(f) < 6 || !strings.HasPrefix(filepath.Base(f[5]), "libpulsecore-") {
			continue
		}
		if len(f) > 6 {
			return "", 0, errReplaced
		}
		n, err := strconv.ParseUint(f[4], 10, 64)
		if err != nil || path != "" && (path != f[5] || inode != n) {
			return "", 0, errors.New("its files are not clear")
		}
		path, inode = f[5], n
	}
	if path == "" {
		return "", 0, errors.New("it has no libpulsecore")
	}
	return path, inode, nil
}
