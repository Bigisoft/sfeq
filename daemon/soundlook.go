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
// While PulseAudio waits, no player gets its sound through. On the phone one
// list of the streams was enough for a gap in a song, about every third time. So:
//   - nothing is asked because a song starts where it should (placed.go), plays
//     or is paused: what changed of it, and an answer that is old, wait until
//     nothing plays (soundsleep.go) and no stream has changed for looksQuiet.
//     An equalizer that stands still is found then too, because its output
//     falls asleep. Whatever else happens, as a call, a recording, another
//     route or an output that comes or goes, counts at once, and so do the
//     streams then;
//   - elsewhere, as on a Bluetooth device, a new stream counts at once, for it
//     has to be moved to the equalizer, and so does what changes of it in its
//     first seconds; later changes wait;
//   - a stream that ends is taken out of the answer that is kept;
//   - never two of these lists together, and some time between them.
//
// Before a restart of the sound and during a switch of the headphones pactl is
// asked directly.

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	looksKeep   = 5 * time.Minute
	looksWait   = 2 * time.Minute  // a stream that changed waits at most, where the phone does not tell whether something plays
	looksLong   = 30 * time.Minute // while music starts where it should
	looksMore   = time.Minute      // for who looks in between, so that not all are asked for together
	looksSettle = 3 * time.Second  // a new stream is what it stays
	looksQuiet  = 8 * time.Second  // no song starts just now
	looksBusy   = 5 * time.Second  // more may follow a change that is not only of a stream
)

// lookKinds: `pactl list` of these is kept; the events name them so.
var lookKinds = map[string]string{"sink": "sinks", "sink-input": "sink-inputs", "card": "cards", "module": "modules",
	"source-output": "source-outputs"}

type soundLooks struct {
	mu      sync.Mutex
	live    bool // the events come in
	failed  bool // the last question got no answer
	seen    map[string]uint64
	have    map[string]look
	good    map[string]string      // the last answer, also when it is old
	fails   map[string]int         // questions without an answer
	asking  map[string]*sync.Mutex // one question at a time, the others wait for its answer
	open    map[string]bool        // it is being asked for right now
	right   bool                   // music starts where it should
	mics    map[string]bool        // what records: with a call, where a voice starts matters at once
	later   bool                   // a stream changed, that counts when it is quiet
	run     int                    // counts the resets
	port    bool                   // the same of an output that has several ports
	young   map[string]time.Time   // when the streams came
	sleep   func(now time.Time) (state sleepState, trusted bool)
	trusted bool      // the silence was seen
	quiet   time.Time // when that is
	since   time.Time // the first of them, they do not wait for ever
	busy    time.Time // until then a stream that changes counts at once
	moved   time.Time // the last change of a stream, output, card or route
	borns   uint64    // the streams that appeared
	after   func(time.Duration, func())
	ask     func(what string) (string, error)
	now     func() time.Time
}

type look struct {
	out  string
	at   time.Time
	seen uint64
}

func newSoundLooks(ask func(string) (string, error), now func() time.Time) *soundLooks {
	l := &soundLooks{sleep: func(time.Time) (sleepState, bool) { return sleepUnknown, false }, asking: map[string]*sync.Mutex{}, ask: ask, after: func(d time.Duration, f func()) { time.AfterFunc(d, f) }}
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
	l.run++
	l.port, l.young, l.since = false, map[string]time.Time{}, time.Time{}
	l.right, l.later, l.quiet, l.busy, l.mics = false, false, time.Time{}, time.Time{}, map[string]bool{}
	l.moved, l.trusted = now(), false
}

// calm: whether music starts where it should, so that a new stream can wait.
func (l *soundLooks) calm(right bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.right && !right {
		l.settled()
	}
	l.right = right
}

// settled: what waited counts now. l.mu is held.
func (l *soundLooks) settled() {
	if l.later {
		l.later = false
		l.seen["sink-inputs"]++
	}
	if l.port {
		l.port = false
		l.seen["sinks"]++
	}
}

// wait: what changed counts when it is quiet. l.mu is held.
func (l *soundLooks) wait() {
	if !l.later && !l.port {
		l.since = l.now()
	}
	l.quiet = l.now().Add(looksQuiet)
}

// lookQuiet lets it count then. l.mu is held.
func (l *soundLooks) lookQuiet() {
	if !l.later && !l.port {
		return
	}
	waited, quiet := l.now().Sub(l.since), !l.now().Before(l.quiet)
	switch state, trusted := l.sleep(l.now()); {
	case state == sleepUnknown && (quiet || waited >= looksWait),
		state == soundSleeps && quiet,
		state == soundPlays && !trusted && waited >= looksLong: // perhaps this phone's outputs never sleep
		l.settled()
	}
}

// mayAsk: an answer that is only old is not asked for anew while music plays.
// l.mu is held.
func (l *soundLooks) mayAsk(what string, age time.Duration) bool {
	if what != "sinks" && what != "sink-inputs" {
		return true
	}
	state, trusted := l.sleep(l.now())
	return state != soundPlays || !trusted && age >= 2*looksLong
}

// old: how long an answer is kept without an event. l.mu is held.
func (l *soundLooks) old() time.Duration {
	if l.right {
		return looksLong
	}
	return looksKeep
}

// kept is what is known of the outputs and streams without asking.
func (l *soundLooks) kept() (sinks, inputs string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, sok := l.have["sinks"]
	i, iok := l.have["sink-inputs"]
	return s.out, i.out, l.live && sok && iok
}

// waits: a stream changed, and what it is now is not known yet.
func (l *soundLooks) waits() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.later
}

// births counts the streams that appeared.
func (l *soundLooks) births() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.borns
}

// still says for how long no stream, output, card or route has changed and
// when that was; ok false: the events do not come in.
func (l *soundLooks) still() (d time.Duration, last time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now().Sub(l.moved), l.moved, l.live
}

// clock is the time it goes by.
func (l *soundLooks) clock() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now()
}

var looks *soundLooks

func init() { looks = newSoundLooks(askApart, time.Now) } // askApart looks at it itself

var (
	apartMu   sync.Mutex
	apartLast time.Time
	apart     = 250 * time.Millisecond // between two lists the audio thread is asked for
)

// askApart is `pactl list what`, and for those two one at a time. The check for
// an output of the music asks for the outputs itself, so it never runs while
// this holds the turn. It runs again after each wait; without events, where it
// would ask anew and have to wait again each time, only once.
func askApart(what string) (string, error) {
	if what != "sinks" && what != "sink-inputs" || fakePactl.Load() != nil {
		return runPactl("list", what)
	}
	check := touchesStreams([]string{"list", what})
	for tries := 0; ; tries++ {
		if check {
			if err := routeGuard(); err != nil {
				return "", err
			}
		}
		began := time.Now()
		apartMu.Lock()
		wait := time.Until(apartLast.Add(apart))
		if wait <= 0 && time.Since(began) < 20*time.Millisecond || tries > 10 {
			out, err := execPactl("list", what)
			apartLast = time.Now()
			apartMu.Unlock()
			return out, err
		}
		apartMu.Unlock()
		time.Sleep(wait)
		check = check && tries < 5 && looks.hears()
	}
}

// hears: the events come in, so what is kept is known to be right.
func (l *soundLooks) hears() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.live
}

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
	age := l.now().Sub(h.at)
	fresh := ok && l.live && h.seen == seen && (age < l.old()+looksMore || !l.mayAsk(what, age))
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
	if k != "" && k != "source-outputs" {
		l.moved = l.now()
	}
	if k == "sink-inputs" && strings.Contains(line, "'new'") {
		l.borns++
	}
	if k == "source-outputs" {
		if l.mics[eventIndex(line)] = true; strings.Contains(line, "'remove'") {
			delete(l.mics, eventIndex(line))
		}
	}
	isNew, gone := strings.Contains(line, "'new'"), strings.Contains(line, "'remove'")
	calm := len(l.mics) == 0 && !l.now().Before(l.busy)
	if k == "sink-inputs" {
		if isNew {
			l.young[eventIndex(line)] = l.now()
		} else if gone {
			delete(l.young, eventIndex(line))
		} else if l.now().Sub(l.young[eventIndex(line)]) >= looksBusy {
			// of several Bluetooth devices, which one plays matters at once
			calm = calm && strings.Count(l.good["sinks"], "\tName: bluez_sink.") < 2
		} else {
			calm = calm && l.right
		}
	}
	switch {
	case k == "":
		return e
	case k == "sinks" && !isNew && !gone && l.dullSink(eventIndex(line)):
		e.when = evQuiet
		return e
	case k == "sink-inputs" && gone && l.dropStream(eventIndex(line)):
		return e
	case k == "sink-inputs" && !gone && calm && (l.right || !isNew):
		l.wait()
		e.when, l.later = evWait, true
		return e
	case k == "sinks" && !isNew && !gone && calm && l.right:
		l.wait()
		e.when, l.port = evWait, true
		return e
	case k == "sink-inputs":
		if isNew {
			// the policy may still sort it into another group, without an event
			run := l.run
			l.after(looksSettle, func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				if l.run == run {
					l.seen["sink-inputs"]++
				}
			})
		}
	case k == "sinks" && !isNew && !gone: // it woke up, or its port is another one; another route changes the policy module too
	case k != "source-outputs" || isNew:
		l.busy = l.now().Add(looksBusy)
		if l.later || l.port {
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
	evSoon  = iota // as its kind does
	evQuiet        // it changes nothing that is read here
	evWait         // a stream that can wait: the regular look sees it
	evNow          // the streams that waited cannot any more
)

// a line of "Ports:", not one of the formats after it
var rePort = regexp.MustCompile(`(?m)^\t\t\S+: .*\((?:type: |priority: |priority )`)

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

// dullSink: only its state or volume can have changed, as it has no two ports to
// choose from. Who needs the state asks anew (stale). l.mu is held.
func (l *soundLooks) dullSink(idx string) bool {
	h, ok := l.have["sinks"]
	if !ok {
		return false
	}
	from, to, ok := block(h.out, "Sink #"+idx)
	return ok && len(rePort.FindAllStringIndex(h.out[from:to], 2)) < 2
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
	if l.live, l.later, l.port = l.live && live, false, false; !live {
		l.trusted = false
		clear(l.mics)
		clear(l.young)
	}
	for _, k := range lookKinds {
		l.seen[k]++
	}
}

// movedStream: this service moved a stream; that changes no output.
func (l *soundLooks) movedStream() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.later = false
	l.seen["sink-inputs"]++
}

// news counts the changes that matter to the regular look; ok false: look
// also without one, because the events do not come in, the last question got
// no answer, or an answer is too old.
func (l *soundLooks) news() (n uint64, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.trusted {
		// see it asleep before the first song, to know that it does; an answer
		// without a service is about the one that ended
		state, trusted := l.sleep(l.now())
		l.trusted = state == soundSleeps && trusted
	}
	l.lookQuiet()
	n = l.seen["sinks"] + l.seen["sink-inputs"]
	ok = l.live && !l.failed
	oldest, old := "", l.old()
	for k, h := range l.have {
		if age := l.now().Sub(h.at); age >= old && l.mayAsk(k, age) && (oldest == "" || h.at.Before(l.have[oldest].at)) {
			oldest = k
		}
	}
	if oldest != "" && (!l.now().Before(l.quiet) || l.now().Sub(l.have[oldest].at) >= old+looksMore) { // one in each round, not all together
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
	waited := looks.waits()
	news, ok := looks.news()
	if waited && !looks.waits() && levelWaits.Load() {
		levelLook(0) // a pause
	}
	routeMu.Lock()
	suspects := len(stalls.since) > 0
	routeMu.Unlock()
	watch, sweep := round.next(news, ok && sinkExists(), suspects)
	if sweep = sweep || round.n%6 == 0 && (sweepAgain.Load() || guardAgain.Load() || routeAgain.Load()); sweep {
		sweepAgain.Store(false)
	}
	if watch {
		watchdog()
	}
	checkLost()
	resumeHeld()
	if sweep {
		// the move memory keeps it from moving a stream the policy put back
		ensureSink()
		followSound()
		checkOutput()
		routeMu.Lock()
		clearStandin(lookingParkOps(), false) // could not be done while the sound service hung
		routeMu.Unlock()
		checkCallMusic() // for the streams that waited
		route()
		if guardAgain.Load() {
			checkGuard()
		}
		if routeAgain.Load() {
			askRouteSoon()
		}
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
