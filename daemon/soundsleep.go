package main

// Whether the sound service plays anything, without asking it.
//
// PulseAudio has a thread for every output. While one plays, its thread wakes
// up for every piece of sound, 20 times a second and more; when nothing plays,
// the output is suspended and its thread sleeps. The kernel counts how often a
// thread waited (voluntary_ctxt_switches in /proc), and reading that disturbs
// nobody. A `pactl list` does: PulseAudio waits for the thread that plays, and
// on the phone one list of the streams was enough for a gap in a song.
//
// A phone that tries to sleep wakes all threads, the same number of times: on
// the Jolla up to 14 a second, while nothing plays. So a thread is compared
// with the one that woke up least, which plays nothing: there are always some
// for outputs and microphones that are not in use. Threads with the name of
// the program itself are not outputs; one of them wakes up all the time.

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sleepLeast = 4 * time.Second  // between two looks that show it sleeps
	sleepMost  = 15 * time.Second // longer ago says nothing: a song may have ended or begun
	sleepWakes = 10               // more than the quietest thread by so many: it plays, and be it for half a second
	sleepAmong = 3                // with fewer threads there is none to compare with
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
	pid, wakes, ok := s.read()
	if !ok || len(wakes) < sleepAmong {
		s.at, s.state = time.Time{}, sleepUnknown
		return s.state, s.slept
	}
	if pid != s.pid {
		s.pid, s.at, s.slept = pid, time.Time{}, false
	}
	known := !s.at.IsZero() && since >= 0 && since <= sleepMost
	least, most := int64(math.MaxInt64), int64(0)
	for t, n := range wakes {
		was, ok := s.wakes[t]
		known = known && ok // a new output: see what it does first
		least, most = min(least, n-was), max(most, n-was)
	}
	switch {
	case !known, most-least >= sleepWakes:
		s.state = soundPlays
	case since < sleepLeast:
		return s.state, s.slept // too soon to tell
	default:
		s.state = soundSleeps
	}
	s.slept = s.slept || s.state == soundSleeps
	s.at, s.wakes = now, wakes
	return s.state, s.slept
}

// readSoundThreads: the threads that have a name of their own.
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
	name := func(status string) string { l, _, _ := strings.Cut(status, "\n"); return l }
	main, err := os.ReadFile(filepath.Join(proc, pid, "task", pid, "status"))
	if err != nil {
		return "", nil, false
	}
	wakes = map[string]int64{}
	for _, t := range tasks {
		b, err := os.ReadFile(filepath.Join(proc, pid, "task", t.Name(), "status"))
		if err != nil {
			continue // it ended
		}
		if name(string(b)) == name(string(main)) {
			continue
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
