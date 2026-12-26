package main

// What the sound service has, asked for only when it changed.
//
// `pactl list` is not free: it starts a program, and PulseAudio's main thread
// asks the audio thread once or twice for every output and stream and waits
// for each answer. Asking every few seconds, day and night, costs battery for
// answers that are the same as before.
//
// PulseAudio tells `pactl subscribe` about every change of what is read here:
// the state and port of an output, a stream that comes, goes, moves, pauses
// or plays, a card's profile, the policy's target in its module. So an answer
// is kept until such an event, or until this service changed something
// itself, and all who look in between share it. In case an event is ever
// lost, an answer is not kept for longer than looksKeep.
//
// Before a restart of the sound and during a switch of the headphones pactl is
// asked directly.

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	looksKeep   = 5 * time.Minute
	looksSettle = 3 * time.Second // a new stream is what it stays
)

// lookKinds: `pactl list` of these is kept; the events name them so.
var lookKinds = map[string]string{"sink": "sinks", "sink-input": "sink-inputs", "card": "cards", "module": "modules",
	"source-output": "source-outputs"}

type soundLooks struct {
	mu     sync.Mutex
	live   bool // the events come in
	failed bool // the last question got no answer
	seen   map[string]uint64
	have   map[string]look
	good   map[string]string      // the last answer, also when it is old
	fails  map[string]int         // questions without an answer
	asking map[string]*sync.Mutex // one question at a time, the others wait for its answer
	ask    func(what string) (string, error)
	now    func() time.Time
}

type look struct {
	out  string
	at   time.Time
	seen uint64
}

func newSoundLooks(ask func(string) (string, error), now func() time.Time) *soundLooks {
	l := &soundLooks{asking: map[string]*sync.Mutex{}, ask: ask}
	for _, k := range lookKinds {
		l.asking[k] = &sync.Mutex{}
	}
	l.reset(now)
	return l
}

func (l *soundLooks) reset(now func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.live, l.failed, l.seen, l.have, l.now = false, false, map[string]uint64{}, map[string]look{}, now
	l.good, l.fails = map[string]string{}, map[string]int{}
}

// clock is the time it goes by.
func (l *soundLooks) clock() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now()
}

var looks = newSoundLooks(func(what string) (string, error) { return runPactl("list", what) }, time.Now)

// list is `pactl list what`, from memory when nothing changed since.
func (l *soundLooks) list(what string) (string, error) {
	l.mu.Lock()
	fails := l.fails[what]
	l.mu.Unlock()
	one := l.asking[what]
	one.Lock()
	defer one.Unlock()
	l.mu.Lock()
	if l.fails[what] != fails { // the one we waited for got no answer
		l.mu.Unlock()
		return "", errNoAnswer
	}
	h, ok := l.have[what]
	seen := l.seen[what] // before asking: what changes meanwhile counts as new
	fresh := ok && l.live && h.seen == seen && l.now().Sub(h.at) < looksKeep
	l.mu.Unlock()
	if fresh {
		return h.out, nil
	}
	out, err := l.ask(what)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed = err != nil; l.failed {
		delete(l.have, what)
		l.fails[what]++
		return "", err
	}
	l.have[what], l.good[what] = look{out, l.now(), seen}, out
	return out, nil
}

var errNoAnswer = errors.New("the sound service does not answer")

// last is list, or the last answer there was: a sound service that is busy
// still has what it had.
func (l *soundLooks) last(what string) string {
	out, err := l.list(what)
	if err != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.good[what]
	}
	return out
}

// stale: the answer may be old although no event said so.
func (l *soundLooks) stale(what string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen[what]++
}

// pactl answers what is kept, all else goes to the sound service.
func (l *soundLooks) pactl(args ...string) (string, error) {
	if len(args) == 2 && args[0] == "list" && l.asking[args[1]] != nil {
		return l.list(args[1])
	}
	return pactl(args...)
}

// eventKind: which list a line of `pactl subscribe` is about, "": none.
func eventKind(line string) string {
	_, on, _ := strings.Cut(line, "' on ")
	kind, _, _ := strings.Cut(on, " #")
	return lookKinds[kind]
}

// event takes every line of `pactl subscribe`. The first one, whatever it is
// about (each question of ours makes some), shows that the events come in.
func (l *soundLooks) event(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.live {
		l.live = true
		clear(l.have) // from before the events were followed
	}
	if k := eventKind(line); k != "" {
		l.seen[k]++
	}
}

// changed: this service changed something, or the events ended (live false).
func (l *soundLooks) changed(live bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.live = l.live && live
	for _, k := range lookKinds {
		l.seen[k]++
	}
}

// news counts the changes that matter to the regular look; ok false: look
// also without one, because the events do not come in, the last question got
// no answer, or an answer is too old.
func (l *soundLooks) news() (n uint64, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n = l.seen["sinks"] + l.seen["sink-inputs"]
	ok = l.live && !l.failed
	for k, h := range l.have {
		if l.now().Sub(h.at) >= looksKeep {
			delete(l.have, k)
			ok = false
		}
	}
	return n, ok
}

// changesSound: a pactl call that is no question.
func changesSound(args []string) bool {
	switch args[0] {
	case "list", "info":
		return false
	case "send-message":
		return args[len(args)-1] != "get-codec"
	}
	return true
}

// ---------- the regular look ----------

const soundLook = 5 * time.Second

// soundRound is the state of the regular look at the sound service.
type soundRound struct {
	watched, swept uint64 // the news the watchdog and the sweep have seen
	n              int
}

// next says what to do in this round: the watchdog looks after a change and
// goes on while it suspects something; the sweep, a safety net in case an
// event was not understood, follows within 30 seconds after a change. Without
// changes there is nothing to do, except now and then.
func (r *soundRound) next(news uint64, ok, suspects bool) (watch, sweep bool) {
	watch = !ok || suspects || news != r.watched
	r.watched = news
	if r.n++; r.n%6 == 0 {
		sweep = !ok || news != r.swept
		r.swept = news
	}
	return watch, sweep
}

var (
	round      soundRound  // only of the loop
	sweepAgain atomic.Bool // something could not be done yet: sweep without a change too
)

// lookAtSound runs every soundLook.
func lookAtSound() {
	news, ok := looks.news()
	routeMu.Lock()
	suspects := len(stalls.since) > 0
	routeMu.Unlock()
	watch, sweep := round.next(news, ok && sinkExists(), suspects)
	if sweep = sweep || round.n%6 == 0 && sweepAgain.Load(); sweep {
		sweepAgain.Store(false)
	}
	if watch {
		watchdog()
	}
	checkLost()
	if sweep {
		// the move memory keeps it from moving a stream the policy put back
		ensureSink()
		followSound()
		checkOutput()
		routeMu.Lock()
		clearStandin(lookingParkOps(), false) // could not be done while the sound service hung
		routeMu.Unlock()
		route()
	}
}

// ---------- one loop for all that is looked after regularly ----------

type job struct {
	every time.Duration
	run   func()
	next  time.Time
	busy  chan struct{}
}

func newJob(every time.Duration, run func()) *job {
	return &job{every: every, run: run, busy: make(chan struct{}, 1)}
}

// runJobs starts the ones that are due. Each runs by itself, so one that
// waits for a hanging device holds up no other, and never twice at a time.
func runJobs(jobs []*job, ticks <-chan time.Time) {
	for now := range ticks {
		for _, j := range jobs {
			if now.Before(j.next) {
				continue
			}
			select {
			case j.busy <- struct{}{}:
				j.next = now.Add(j.every - jobSlack)
				go func() {
					defer func() { <-j.busy }()
					j.run()
				}()
			default:
			}
		}
	}
}

const (
	jobTick  = time.Second
	jobSlack = jobTick / 2 // a tick may come a little early
)
