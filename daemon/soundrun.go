package main

// How long the running sound service will still find Bluetooth devices.
//
// PulseAudio's policy module tells ohmd about every sink, source and card
// that comes or goes, as a call that asks for an answer; ohmd takes it and
// never answers. The system bus keeps such a call as unanswered for as long
// as the sound service runs and refuses all its further calls at 512, also
// the ones that open a Bluetooth device's music channel. Then every device
// connects without sound until the sound service starts anew.
//
// The number itself cannot be read without root, so it is estimated from
// what comes and goes: the numbers PulseAudio gives them say how many there
// were before this service looked, its events tell the rest. When it gets
// close the user is told, once per run of the sound service. Only a tap on
// "Restart sound" restarts it (restartsound.go).

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	soundStartCalls = 6   // what the policy module sends when it starts
	soundAdviceAt   = 400 // of 512: time to tell
	soundStuckFrom  = 250 // below that the limit is not the reason, even if half was missed
	soundStuckFast  = 3 * time.Second
)

var reSoundCall = regexp.MustCompile(`^Event '(?:(?:new|remove)' on (?:sink|source|card)|change' on card) #`)

// soundRun is kept over restarts of this service, but not of the phone.
type soundRun struct {
	Start int64 `json:"start"` // of the sound service, 0: not known
	Calls int   `json:"calls"`
	Told  bool  `json:"told"`
	// the notification with "Restart sound" that may still be there
	Note uint32 `json:"note,omitempty"`
}

type soundCount struct {
	sync.Mutex
	run  soundRun
	path string
}

var soundCalls = &soundCount{path: filepath.Join(runtimeDir(), "sfeq-sound.json")}

func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
}

// soundCallsBefore: what the running sound service has sent up to now, from
// the highest numbers in use and how many of them are still there.
func soundCallsBefore(pactl func(...string) (string, error)) (int, bool) {
	n := soundStartCalls
	for _, kind := range []string{"sinks", "sources", "cards"} {
		out, err := pactl("list", "short", kind)
		if err != nil {
			return 0, false
		}
		came, there := 0, 0
		for _, l := range strings.Split(out, "\n") {
			id, _, _ := strings.Cut(l, "\t")
			if i, err := strconv.Atoi(id); err == nil {
				came, there = max(came, i+1), there+1
			}
		}
		n += came + came - there
	}
	return n, true
}

// forget: the sound service may have started anew, nothing is known until
// begin.
func (c *soundCount) forget() {
	c.Lock()
	defer c.Unlock()
	c.run = soundRun{}
}

// follows: it counts for the sound service that started then.
func (c *soundCount) follows(start time.Time) bool {
	c.Lock()
	defer c.Unlock()
	return c.run.Start != 0 && !start.IsZero() && c.run.Start == start.UnixNano()
}

// begin: this service follows the events of the sound service from now on.
// It returns the notification of an earlier run, 0: none.
func (c *soundCount) begin(start time.Time, before int) (old uint32) {
	c.Lock()
	defer c.Unlock()
	if start.IsZero() {
		c.run = soundRun{}
		return 0
	}
	run := soundRun{Start: start.UnixNano(), Calls: before}
	if c.run.Start == 0 {
		if b, err := os.ReadFile(c.path); err == nil {
			_ = json.Unmarshal(b, &c.run)
		}
	}
	if run.Start == c.run.Start {
		run.Calls, run.Told, run.Note = max(run.Calls, c.run.Calls), c.run.Told, c.run.Note
	} else {
		old = c.run.Note
	}
	c.run = run
	c.save()
	return old
}

func (c *soundCount) note() uint32 {
	c.Lock()
	defer c.Unlock()
	return c.run.Note
}

func (c *soundCount) setNote(id uint32) {
	c.Lock()
	defer c.Unlock()
	if c.run.Start != 0 {
		c.run.Note = id
		c.save()
	}
}

// followSound begins the count, unless it runs already or the sound service
// does not answer (then it is called again later).
func followSound() {
	start := soundServiceStart()
	if start.IsZero() || soundCalls.follows(start) {
		return
	}
	n, ok := soundCallsBefore(pactl)
	if !ok {
		return
	}
	if old := soundCalls.begin(start, n); old != 0 {
		closeNotification(old) // the sound is restarted already
	}
	adviseRestart()
}

func (c *soundCount) save() {
	b, _ := json.Marshal(c.run)
	if err := os.WriteFile(c.path, b, 0600); err != nil {
		log.Printf("sound service: %v", err)
	}
}

// event counts a line of pactl subscribe.
func (c *soundCount) event(line string) {
	if !reSoundCall.MatchString(line) {
		return
	}
	c.Lock()
	defer c.Unlock()
	if c.run.Start == 0 {
		return // begin counts it
	}
	c.run.Calls++
	c.save()
}

func (c *soundCount) calls() int {
	c.Lock()
	defer c.Unlock()
	return c.run.Calls
}

// advised: a restart of the sound is a good idea.
func (c *soundCount) advised() bool {
	c.Lock()
	defer c.Unlock()
	return c.run.Start != 0 && c.run.Calls >= soundAdviceAt
}

// due says once per run that the user is to be told.
func (c *soundCount) due() bool {
	c.Lock()
	defer c.Unlock()
	if c.run.Start == 0 || c.run.Calls < soundAdviceAt || c.run.Told {
		return false
	}
	c.run.Told = true
	c.save()
	return true
}

// untell: it could not be shown.
func (c *soundCount) untell() {
	c.Lock()
	defer c.Unlock()
	c.run.Told = false
	c.save()
}

// adviseRestart tells the user when it is time.
func adviseRestart() {
	if !soundCalls.due() {
		return
	}
	log.Printf("sound service: about %d of 512 calls used up, advising a restart of the sound", soundCalls.calls())
	go func() {
		if err := notifyAdvice(); err != nil {
			log.Printf("sound service: notification: %v", err)
			soundCalls.untell()
		}
	}()
}

// soundStuck: a card could not be switched on because the sound service gets
// nothing through to BlueZ any more. A device that hangs takes its time;
// link: BlueZ answers this service and has the device's music channel.
func soundStuck(took time.Duration, link bool, calls int) bool {
	return took < soundStuckFast && link && calls >= soundStuckFrom
}
