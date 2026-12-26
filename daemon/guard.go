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
	"time"
)

// guardServers: checksum of libpulsecore -> package, see guard/servers.
var guardServers = map[string]string{
	"5eb9d3dc9f8b00eceeacc1f0a6575a85a30aa822adbf21679189c0f724b9e12f": "17.0+git2-1.13.1.jolla",
}

const (
	guardModule = "module-sfeq-guard"
	guardFile   = "/usr/lib64/pulse-17.0/modules/" + guardModule + ".so"
	guardSoon   = 10 * time.Minute // an end of the sound service so soon after loading counts against it
	guardUnsure = 5                // so many in a row that seem to be for the user do too
)

// guardRev is the checksum of the module's source, set at build time.
var guardRev = ""

// guardState is what is remembered of the last time it was loaded.
type guardState struct {
	Rev      string    `json:"rev"`
	Server   string    `json:"server"`
	Boot     string    `json:"boot"`
	Run      time.Time `json:"run"`              // start of the sound service it was loaded into
	Loaded   time.Time `json:"loaded"`           // when
	Restarts int       `json:"restarts"`         // how often systemd had started it again by itself
	Unsure   int       `json:"unsure,omitempty"` // ends soon after loading, but not by themselves as far as is known
	Bad      bool      `json:"bad,omitempty"`
}

type guardOps struct {
	pactl    func(args ...string) (string, error)
	server   func() (string, error)    // checksum of the running sound service
	run      func() time.Time          // its start
	restarts func() (int, error)       // systemd's own starts of it
	boot     func() string             // id of this start of the phone
	read     func() (guardState, bool) // false: nothing remembered
	write    func(guardState) error
	now      func() time.Time
	rev      string // of the installed module, "": there is none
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

// endedSoon: the sound service it was loaded into ended soon after, and
// whether by itself. A restart for the user makes systemd count from 0, which
// can also hide an end before it, so those are not trusted without limit.
func (s guardState) endedSoon(run time.Time, restarts int, restartsErr error) (soon, itself bool) {
	soon = run.After(s.Run) && run.Sub(s.Loaded) < guardSoon
	return soon, soon && (restartsErr != nil || restarts > s.Restarts)
}

// keepGuard loads or unloads it. It returns what there is to say, "" if
// nothing.
func keepGuard(o guardOps, want bool) string {
	mods, err := o.pactl("list", "modules")
	if err != nil {
		return ""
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
	if err != nil {
		return fmt.Sprintf("not loaded, the running sound service cannot be told: %v", err)
	}
	pkg := guardServers[sum]
	if pkg == "" {
		return "not loaded, it was not made for this sound service"
	}
	run := o.run()
	if run.IsZero() {
		return "not loaded, the start of the sound service is not known"
	}
	restarts, rerr := o.restarts()
	unsure := 0
	st, known := o.read()
	if known && st.Rev == o.rev && st.Server == sum {
		if st.Bad {
			return "not loaded, the sound service ended soon after the last time"
		}
		if st.Boot == o.boot() {
			if st.Run.Equal(run) {
				return "" // unloaded by hand
			}
			soon, itself := st.endedSoon(run, restarts, rerr)
			if st.Run.IsZero() {
				soon, itself = false, false
			}
			if soon {
				unsure = st.Unsure + 1
			}
			if itself || unsure >= guardUnsure {
				st.Bad = true
				if err := o.write(st); err != nil {
					log.Printf("guard: %v", err)
				}
				return "not loaded, the sound service ended soon after the last time"
			}
		}
	}
	// noted before: it may end the sound service at once
	if err := o.write(guardState{Rev: o.rev, Server: sum, Boot: o.boot(), Run: run, Loaded: o.now(), Restarts: restarts, Unsure: unsure}); err != nil {
		return fmt.Sprintf("not loaded, that cannot be noted: %v", err)
	}
	if _, err := o.pactl("load-module", guardModule, "rev="+o.rev); err != nil {
		return fmt.Sprintf("the sound service does not take it: %v", err)
	}
	return "loaded, for pulseaudio " + pkg
}

// ---------- live ----------

var (
	guardMu   sync.Mutex
	guardSaid string
	guardPath = filepath.Join(dir, "guard.json")
	// replaced in tests
	checkGuard = func() { go guardNow(!compat.Load()) }
)

func guardNow(want bool) {
	guardMu.Lock()
	defer guardMu.Unlock()
	if s := keepGuard(liveGuardOps(), want); s != "" && s != guardSaid {
		guardSaid = s
		log.Printf("guard: %s", s)
	}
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
		now: time.Now,
		rev: rev,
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
		return "", errors.New("its file was replaced")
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
			return "", 0, errors.New("its file was replaced")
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
