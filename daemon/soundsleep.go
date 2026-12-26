package main

// Whether the sound service plays anything, without asking it.
//
// PulseAudio has a thread for every output. While one plays, its thread wakes
// up for every piece of sound, 20 times a second and more; when nothing plays,
// the output is suspended and its thread sleeps. The kernel counts how often a
// thread waited (voluntary_ctxt_switches in /proc), and reading that disturbs
// nobody. A `pactl list` does: PulseAudio waits for the thread that plays, and
// on the phone one list of the streams was enough for a gap in a song.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sleepLeast = time.Second      // between two looks that are compared
	sleepMost  = 15 * time.Second // longer ago says nothing: a song may have ended or begun
	sleepWakes = 5                // fewer in that time: it sleeps, or only an output without a device runs
)

type sleepState int

const (
	sleepUnknown sleepState = iota // this phone does not tell
	soundPlays                     // or it is not known yet
	soundSleeps
)

type soundThreads struct {
	mu    sync.Mutex
	pid   string
	at    time.Time
	wakes map[string]int64 // by thread
	state sleepState
	slept bool // it was seen asleep once, so what it says can be trusted
	read  func() (pid string, wakes map[string]int64, ok bool)
}

func (s *soundThreads) look(now time.Time) (state sleepState, slept bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	since := now.Sub(s.at)
	if !s.at.IsZero() && since >= 0 && since < sleepLeast {
		return s.state, s.slept
	}
	pid, wakes, ok := s.read()
	if !ok || len(wakes) == 0 {
		s.at, s.state = time.Time{}, sleepUnknown
		return s.state, s.slept
	}
	if pid != s.pid {
		s.pid, s.at, s.slept = pid, time.Time{}, false
	}
	s.state = soundSleeps
	if s.at.IsZero() || since < 0 || since > sleepMost {
		s.state = soundPlays
	}
	for t, n := range wakes {
		if was, ok := s.wakes[t]; !ok || n-was >= sleepWakes {
			s.state = soundPlays
		}
	}
	s.slept = s.slept || s.state == soundSleeps
	s.at, s.wakes = now, wakes
	return s.state, s.slept
}

// readSoundThreads: all threads but the main one.
func readSoundThreads(proc, runtime string) (pid string, wakes map[string]int64, ok bool) {
	b, err := os.ReadFile(filepath.Join(runtime, "pid"))
	if err != nil {
		return "", nil, false
	}
	pid = strings.TrimSpace(string(b))
	if _, err := strconv.Atoi(pid); err != nil {
		return "", nil, false
	}
	tasks, err := os.ReadDir(filepath.Join(proc, pid, "task"))
	if err != nil {
		return "", nil, false
	}
	wakes = map[string]int64{}
	for _, t := range tasks {
		if t.Name() == pid {
			continue
		}
		b, err := os.ReadFile(filepath.Join(proc, pid, "task", t.Name(), "status"))
		if err != nil {
			continue // it ended
		}
		_, after, found := strings.Cut(string(b), "\nvoluntary_ctxt_switches:")
		line, _, _ := strings.Cut(after, "\n")
		n, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if !found || err != nil {
			return "", nil, false
		}
		wakes[t.Name()] = n
	}
	return pid, wakes, true
}

var soundSleep = &soundThreads{read: func() (string, map[string]int64, bool) { return readSoundThreads("/proc", pulseRuntime()) }}
