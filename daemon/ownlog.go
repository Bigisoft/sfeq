package main

// The service's own log. A normal user may not read the system journal, so
// sfeq --diag could not show what the service did. The same lines go to a
// small file only its owner can read, with addresses, device names, the user
// and the host name taken out before they are written.

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

var ownLogPath = filepath.Join(home, ".cache", "sfeq", "service.log")

const ownLogMax = 64 << 10

type ownLog struct {
	mu   sync.Mutex
	path string
	max  int64
	now  func() time.Time
	mask func(string) string
}

// Write never fails: the log must not get in the way of the service.
func (l *ownLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line := l.now().Format("2006-01-02 15:04:05") + " " + strings.TrimRight(l.mask(string(p)), "\n") + "\n"
	_ = os.MkdirAll(filepath.Dir(l.path), 0700)
	if fi, err := os.Lstat(l.path); err == nil && fi.Size()+int64(len(line)) > l.max {
		l.shorten()
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return len(p), nil
	}
	defer f.Close()
	_ = f.Chmod(0600)
	_, _ = f.WriteString(line)
	return len(p), nil
}

// shorten keeps the newer half, whole lines only.
func (l *ownLog) shorten() {
	b, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	if keep := int(l.max / 2); len(b) > keep {
		b = b[len(b)-keep:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	tmp := l.path + ".tmp"
	_ = os.Remove(tmp)
	if os.WriteFile(tmp, b, 0600) != nil || os.Rename(tmp, l.path) != nil {
		_ = os.Remove(l.path)
	}
}

// nameSet holds the Bluetooth device names seen, to keep them out of the log.
type nameSet struct {
	mu sync.Mutex
	m  map[string]bool
}

func (s *nameSet) add(names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]bool{}
	}
	for _, n := range names {
		if n != "" {
			s.m[n] = true
		}
	}
}

func (s *nameSet) hide(text string) string {
	s.mu.Lock()
	var names []string
	for n := range s.m {
		names = append(names, n)
	}
	s.mu.Unlock()
	return hideNames(text, names)
}

// hideNames replaces the names, the longest first.
func hideNames(text string, names []string) string {
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	for _, n := range names {
		if len(n) >= 3 {
			text = strings.ReplaceAll(text, n, "(device name)")
		}
	}
	return text
}

// maskPersonal takes out the home path, the user and host name and the
// Bluetooth addresses.
func maskPersonal(t, home, user, host string) string {
	for _, r := range [][2]string{{home, "(home)"}, {user, "(user)"}, {host, "(host)"}} {
		if len(r[0]) >= 2 {
			t = strings.ReplaceAll(t, r[0], r[1])
		}
	}
	return maskDiag(t)
}

var deviceNames nameSet

func userName() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return filepath.Base(home)
}

// startOwnLog sends the log to the file as well as to the journal.
func startOwnLog() {
	host, _ := os.Hostname()
	user := userName()
	log.SetOutput(io.MultiWriter(&ownLog{path: ownLogPath, max: ownLogMax, now: time.Now,
		mask: func(s string) string { return deviceNames.hide(maskPersonal(s, home, user, host)) }}, os.Stderr))
}

func readOwnLog() (string, error) {
	b, err := os.ReadFile(ownLogPath)
	return string(b), err
}
