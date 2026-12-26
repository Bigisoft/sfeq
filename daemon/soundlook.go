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
// PulseAudio's audio thread fills the output in between its answers, and a new
// song has no reserve yet. So nothing is asked because a song starts where it
// should (placed.go): not for the change of the output it wakes up, and for the
// stream itself only looksSettle later. Whatever else happens then, as a call,
// another route or an output that comes or goes, counts at once as before, and
// so does the song. A stream that ends is taken out of the answer that is kept.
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
	looksMost   = looksKeep + time.Minute // for who looks in between, so that not all are asked for together
	looksSettle = 3 * time.Second         // a new stream is what it stays
	looksBusy   = 5 * time.Second         // more may follow a change that is not only of a stream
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
	open   map[string]bool        // it is being asked for right now
	right  bool                   // music starts where it should
	mics   map[string]bool        // what records: with a call, where a voice starts matters at once
	later  bool                   // a stream changed, that counts looksSettle later
	busy   time.Time              // until then a stream that changes counts at once
	after  func(time.Duration, func())
	ask    func(what string) (string, error)
	now    func() time.Time
}

type look struct {
	out  string
	at   time.Time
	seen uint64
}

func newSoundLooks(ask func(string) (string, error), now func() time.Time) *soundLooks {
	l := &soundLooks{asking: map[string]*sync.Mutex{}, ask: ask, after: func(d time.Duration, f func()) { time.AfterFunc(d, f) }}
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
	l.good, l.fails, l.open = map[string]string{}, map[string]int{}, map[string]bool{}
	l.right, l.later, l.busy, l.mics = false, false, time.Time{}, map[string]bool{}
}

// calm: whether music starts where it should, so that a new stream can wait.
func (l *soundLooks) calm(right bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.right = right; !right {
		l.settled()
	}
}

// settled: what waited counts now. l.mu is held.
func (l *soundLooks) settled() {
	if l.later {
		l.later = false
		l.seen["sink-inputs"]++
	}
}

// kept is what is known of the outputs and streams without asking.
func (l *soundLooks) kept() (sinks, inputs string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, sok := l.have["sinks"]
	i, iok := l.have["sink-inputs"]
	return s.out, i.out, l.live && sok && iok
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
	fresh := ok && l.live && h.seen == seen && l.now().Sub(h.at) < looksMost
	l.mu.Unlock()
	if fresh {
		return h.out, nil
	}
	l.mark(what, true)
	out, err := l.ask(what)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open[what] = false
	if l.failed = err != nil; l.failed {
		delete(l.have, what)
		l.fails[what]++
		return "", err
	}
	l.have[what], l.good[what] = look{out, l.now(), seen}, out
	return out, nil
}

func (l *soundLooks) mark(what string, open bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open[what] = open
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
func (l *soundLooks) event(line string) soundEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.live {
		l.live = true
		clear(l.have) // from before the events were followed
	}
	e := soundEvent{line: line}
	k := eventKind(line)
	if k == "source-outputs" {
		if l.mics[eventIndex(line)] = true; strings.Contains(line, "'remove'") {
			delete(l.mics, eventIndex(line))
		}
	}
	switch isNew, gone := strings.Contains(line, "'new'"), strings.Contains(line, "'remove'"); {
	case k == "":
		return e
	case k == "sinks" && !isNew && !gone && l.dullSink(eventIndex(line)):
		e.when = evQuiet
		return e
	case k == "sink-inputs" && gone && l.dropStream(eventIndex(line)):
		return e
	case k == "sink-inputs" && !gone && l.right && len(l.mics) == 0 && !l.now().Before(l.busy):
		if e.when = evSettle; !l.later {
			l.later = true
			l.after(looksSettle, func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				l.settled()
			})
		}
		return e
	case k == "sink-inputs":
		if isNew {
			// the policy may still sort it into another group, without an event
			l.after(looksSettle, func() { l.stale("sink-inputs") })
		}
	case k != "source-outputs" || isNew:
		l.busy = l.now().Add(looksBusy)
		if l.later {
			e.when = evNow
			l.settled()
		}
	}
	l.seen[k]++
	return e
}

// soundEvent is a line of `pactl subscribe` and when it counts.
type soundEvent struct {
	line string
	when int
}

const (
	evSoon   = iota // as its kind does
	evQuiet         // it changes nothing that is read here
	evSettle        // a stream that can wait
	evNow           // the streams that waited cannot any more
)

func eventIndex(line string) string {
	_, n, _ := strings.Cut(line, "#")
	return strings.TrimSpace(n)
}

// block finds the part about one output or stream in a kept answer.
func block(out, head string) (from, to int, ok bool) {
	if head += "\n"; !strings.HasPrefix(out, head) {
		if from = strings.Index(out, "\n"+head) + 1; from == 0 {
			return 0, 0, false
		}
	}
	title, _, _ := strings.Cut(head, "#")
	if n := strings.Index(out[from+1:], "\n"+title+"#"); n >= 0 {
		return from, from + 1 + n + 1, true
	}
	return from, len(out), true
}

// dullSink: only its state or volume can have changed, and nobody here reads
// those: an output without ports that is no Bluetooth device. l.mu is held.
func (l *soundLooks) dullSink(idx string) bool {
	h, ok := l.have["sinks"]
	if !ok {
		return false
	}
	from, to, ok := block(h.out, "Sink #"+idx)
	return ok && !strings.Contains(h.out[from:to], "\tActive Port: ") && !strings.Contains(h.out[from:to], "\tName: bluez_")
}

// dropStream takes a stream that ended out of the kept answer; false: ask
// again. l.mu is held.
func (l *soundLooks) dropStream(idx string) bool {
	h, ok := l.have["sink-inputs"]
	if !ok || l.open["sink-inputs"] || h.seen != l.seen["sink-inputs"] {
		return false
	}
	from, to, ok := block(h.out, "Sink Input #"+idx)
	if !ok {
		return l.later // one that came and went before it counted
	}
	h.out = h.out[:from] + h.out[to:]
	l.have["sink-inputs"], l.good["sink-inputs"] = h, h.out
	return true
}

// changed: this service changed something, or the events ended (live false).
func (l *soundLooks) changed(live bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.live, l.later = l.live && live, false; !live {
		clear(l.mics)
	}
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
	oldest := ""
	for k, h := range l.have {
		if l.now().Sub(h.at) >= looksKeep && (oldest == "" || h.at.Before(l.have[oldest].at)) {
			oldest = k
		}
	}
	if oldest != "" { // one in each round, not all together
		delete(l.have, oldest)
		ok = false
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
