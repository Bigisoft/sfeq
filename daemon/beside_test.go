package main

import (
	"sync"
	"time"
)

var started struct {
	sync.Mutex
	timers []*time.Timer
	run    sync.WaitGroup
}

func init() {
	beside = func(f func()) {
		started.run.Add(1)
		go func() {
			defer started.run.Done()
			f()
		}()
	}
	after = func(d time.Duration, f func()) *time.Timer {
		started.Lock()
		defer started.Unlock()
		var t *time.Timer
		t = time.AfterFunc(d, func() {
			started.Lock()
			mine := false
			for _, o := range started.timers {
				mine = mine || o == t
			}
			if mine {
				started.run.Add(1)
			}
			started.Unlock()
			if mine {
				defer started.run.Done()
				f()
			}
		})
		started.timers = append(started.timers, t)
		return t
	}
}

// endBeside ends what the test started: a timer does not come any more, and what
// runs is waited for. The caller holds no lock.
func endBeside() {
	for {
		started.Lock()
		n := len(started.timers)
		for _, t := range started.timers {
			t.Stop()
		}
		started.timers = nil
		started.Unlock()
		started.run.Wait()
		if n == 0 {
			return
		}
	}
}
