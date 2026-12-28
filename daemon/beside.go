package main

import "time"

// What the service does beside what it is doing, now or a little later. Tests
// replace both, so that nothing runs on into the next test (beside_test.go).
var (
	beside = func(f func()) { go f() }
	after  = time.AfterFunc
)
