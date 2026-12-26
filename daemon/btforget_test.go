package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sfeq/internal/forget"
)

func TestAskingBlueZToForget(t *testing.T) {
	const adapter = "99:99:99:99:99:99"
	name, _ := forget.Name(adapter, earbuds)
	t0 := time.Unix(1000, 0)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	gone, there := btLink{addr: earbuds, adapter: adapter}, btLink{addr: earbuds, adapter: adapter, connected: true}
	begin := func() (*forgetter, func() bool, func(string, int)) {
		f := &forgetter{requests: t.TempDir(), results: t.TempDir(), asked: map[string]forgetAsk{}}
		asked := func() bool { _, err := os.Stat(filepath.Join(f.requests, name)); return err == nil }
		return f, asked, func(text string, s int) {
			_ = os.Remove(filepath.Join(f.requests, name))
			p := filepath.Join(f.results, name)
			if err := os.WriteFile(p, []byte(text+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_ = os.Chtimes(p, at(s), at(s))
		}
	}
	f, asked, answer := begin()
	if f.step(there, at(0)) != forgetWait || asked() {
		t.Error("not while the device is connected")
	}
	answer(forget.Refused, -100) // of another day
	if f.step(gone, at(2)) != forgetWait || !asked() {
		t.Error("ask as soon as it is disconnected")
	}
	if got := f.step(gone, at(4)); got != forgetWait {
		t.Errorf("an old answer does not count: %v", got)
	}
	answer(forget.Later, 5)
	if f.step(gone, at(6)) != forgetWait || asked() {
		t.Error("not now: wait before asking again")
	}
	if f.step(gone, at(14)); !asked() {
		t.Error("ask again")
	}
	answer(forget.Done, 15)
	if got := f.step(gone, at(16)); got != forgetDone {
		t.Errorf("done: %v", got)
	}

	f, _, answer = begin()
	f.step(gone, at(0))
	answer(forget.Refused, 1)
	if got := f.step(gone, at(2)); got != forgetRefused {
		t.Errorf("refused: %v", got)
	}

	// an answer that cannot be read is no refusal
	f, _, _ = begin()
	f.step(gone, at(0))
	if err := os.Mkdir(filepath.Join(f.results, name), 0700); err != nil {
		t.Fatal(err)
	}
	if got := f.step(gone, at(2)); got != forgetWait {
		t.Errorf("unreadable: %v", got)
	}

	f, asked, _ = begin()
	f.step(gone, at(0))
	if got := f.step(gone, at(20)); got != forgetSilent || asked() {
		t.Errorf("no helper: %v, the request must go", got)
	}
	if got := f.step(btLink{addr: earbuds}, at(30)); got != forgetRefused {
		t.Errorf("adapter unknown: %v", got)
	}
}

// The helper is started by a change in the folder. One that came just when it
// ended is touched, which is a change too.
func TestMissedRequestIsTouched(t *testing.T) {
	d := t.TempDir()
	f := &forgetter{requests: d, results: t.TempDir(), asked: map[string]forgetAsk{}}
	l, t0 := btLink{addr: earbuds, adapter: "99:99:99:99:99:99"}, time.Unix(1000, 0)
	f.step(l, t0)
	name, _ := forget.Name(l.adapter, l.addr)
	old := time.Unix(1, 0)
	if err := os.Chtimes(filepath.Join(d, name), old, old); err != nil {
		t.Fatal(err)
	}
	touched := func() bool { fi, err := os.Stat(filepath.Join(d, name)); return err == nil && fi.ModTime().After(old) }
	if f.step(l, t0.Add(2*time.Second)); touched() {
		t.Error("the helper may still be at work")
	}
	if f.step(l, t0.Add(6*time.Second)); !touched() {
		t.Error("not touched")
	}
}

// Something in the folder that the helper may not remove must not start it
// over and over.
func TestHelperStartsOnAChangeOnly(t *testing.T) {
	b, err := os.ReadFile("../config/sfeq-bt-forget.path")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, "\nPathChanged="+forget.RequestDir+"\n") || strings.Contains(s, "\nDirectoryNotEmpty=") {
		t.Errorf("%s", s)
	}
}
