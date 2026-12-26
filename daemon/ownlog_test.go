package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOwnLogIsPrivateMaskedAndCapped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cache", "sfeq", "service.log")
	names := &nameSet{}
	names.add("Secret Speaker")
	l := &ownLog{path: p, max: 2000, now: func() time.Time { return time.Unix(0, 0).UTC() },
		mask: func(s string) string {
			return names.hide(maskPersonal(s, "/home/secretuser", "secretuser", "secrethost"))
		}}
	n, err := l.Write([]byte("Secret Speaker 2C:53:D7:11:22:33 on secrethost: /home/secretuser/.config\n"))
	if err != nil || n == 0 {
		t.Fatal(n, err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Secret Speaker", "11:22:33", "secretuser", "secrethost"} {
		if strings.Contains(string(b), s) {
			t.Errorf("%q is in the log: %s", s, b)
		}
	}
	if !strings.Contains(string(b), "2C:53:D7:xx:xx:xx") || !strings.HasPrefix(string(b), "1970-01-01 00:00:00 ") {
		t.Errorf("got %s", b)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	_ = os.Chmod(p, 0644) // loosened by something: tightened again
	for i := 0; i < 200; i++ {
		_, _ = l.Write([]byte("line of the log\n"))
		if fi, _ := os.Stat(p); fi.Size() > 2000 {
			t.Fatalf("grew to %d bytes", fi.Size())
		}
	}
	fi, _ = os.Stat(p)
	if fi.Mode().Perm() != 0600 || fi.Size() < 500 {
		t.Errorf("mode %v size %d", fi.Mode().Perm(), fi.Size())
	}
	b, _ = os.ReadFile(p)
	for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if ln != "1970-01-01 00:00:00 line of the log" {
			t.Fatalf("cut line %q", ln)
		}
	}
}

// A log that cannot be written must not stop the journal output.
func TestOwnLogNeverFails(t *testing.T) {
	d := t.TempDir()
	_ = os.WriteFile(filepath.Join(d, "f"), nil, 0600)
	l := &ownLog{path: filepath.Join(d, "f", "service.log"), max: 100, now: time.Now, mask: func(s string) string { return s }}
	if n, err := l.Write([]byte("x\n")); n != 2 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
}
