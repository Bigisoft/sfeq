package main

// sfeq --diag: one text file with what is needed to see why the equalizer
// does not work on a phone, saved in the home folder. Bluetooth addresses
// are masked (the first three bytes, the maker, stay), the sound service
// cookie and the host name are left out.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

var (
	reBtAddrAny = regexp.MustCompile(`([0-9A-Fa-f]{2})([:_])([0-9A-Fa-f]{2})[:_]([0-9A-Fa-f]{2})[:_][0-9A-Fa-f]{2}[:_][0-9A-Fa-f]{2}[:_][0-9A-Fa-f]{2}`)
	reSecretLine = regexp.MustCompile(`(?m)^(\s*(?:Cookie|Host Name):).*$`)
)

// maskDiag hides what the report must not carry.
func maskDiag(s string) string {
	s = reBtAddrAny.ReplaceAllString(s, "${1}${2}${3}${2}${4}${2}xx${2}xx${2}xx")
	return reSecretLine.ReplaceAllString(s, "${1} (left out)")
}

// diagEnv is what the report reads, replaced in tests.
type diagEnv struct {
	run       func(name string, args ...string) (string, error)
	files     []string
	policyDir string
	state     func() (string, error)
	env       []string
}

func diagReport(e diagEnv) string {
	var b strings.Builder
	sec := func(title, body string) {
		fmt.Fprintf(&b, "\n===== %s =====\n%s\n", title, strings.TrimRight(body, "\n"))
	}
	cmd := func(title, name string, args ...string) {
		out, err := e.run(name, args...)
		if err != nil {
			out += fmt.Sprintf("\n(could not run %s %s: %v)", name, strings.Join(args, " "), err)
		}
		sec(title, out)
	}
	fmt.Fprintf(&b, "Equalizer (sfeq) diagnostic report, %s\n", time.Now().Format(time.RFC1123))
	b.WriteString("What the equalizer sees on this phone. Bluetooth addresses are shortened, no passwords or keys are included.\n")
	for _, f := range e.files {
		body, err := os.ReadFile(f)
		if err != nil {
			sec("file "+f, fmt.Sprintf("(missing: %v)", err))
			continue
		}
		sec("file "+f, string(body))
	}
	var loc []string
	for _, kv := range e.env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "LANG" || k == "LANGUAGE" || strings.HasPrefix(k, "LC_") {
			loc = append(loc, kv)
		}
	}
	sort.Strings(loc)
	sec("language settings", strings.Join(loc, "\n"))
	st, err := e.state()
	if err != nil {
		st = fmt.Sprintf("(the equalizer service did not answer: %v)", err)
	}
	sec("equalizer service state", st)
	cmd("sound service: info", "pactl", "info")
	cmd("sound service: outputs (sinks)", "pactl", "list", "sinks")
	cmd("sound service: playing streams (sink inputs)", "pactl", "list", "sink-inputs")
	cmd("sound service: modules", "pactl", "list", "modules")
	cmd("sound service: cards", "pactl", "list", "cards")
	ents, err := os.ReadDir(e.policyDir)
	if err != nil {
		sec("audio policy files "+e.policyDir, fmt.Sprintf("(cannot list: %v)", err))
	} else {
		var names, lines []string
		for _, en := range ents {
			names = append(names, en.Name())
			body, err := os.ReadFile(filepath.Join(e.policyDir, en.Name()))
			if err != nil {
				continue
			}
			for i, l := range strings.Split(string(body), "\n") {
				if strings.Contains(l, "internal") {
					lines = append(lines, fmt.Sprintf("%s:%d: %s", en.Name(), i+1, l))
				}
			}
		}
		sec("audio policy files "+e.policyDir, strings.Join(names, "\n"))
		sec("audio policy lines naming the group internal", strings.Join(lines, "\n"))
	}
	cmd("equalizer service log (last 300 lines)", "journalctl", "--user", "-u", "sfeq.service", "-n", "300", "--no-pager")
	return maskDiag(b.String())
}

// diagRun runs a command for the report; pactl always in the C locale.
func diagRun(name string, args ...string) (string, error) {
	if name == "pactl" {
		return pactl(args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Env = cLocaleEnv(os.Environ())
	c.WaitDelay = 2 * time.Second
	out, err := c.CombinedOutput()
	return string(out), err
}

// diagState asks the running service over the session bus.
func diagState() (string, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return "", err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var s string
	err = conn.Object("org.sfeq", "/org/sfeq").CallWithContext(ctx, "org.sfeq.State", 0).Store(&s)
	return s, err
}

// runDiag writes the report into the home folder and prints its path.
func runDiag() error {
	rep := diagReport(diagEnv{
		run:       diagRun,
		files:     []string{"/etc/os-release", "/etc/hw-release"},
		policyDir: filepath.Dir(policyFile),
		state:     diagState,
		env:       os.Environ(),
	})
	p := filepath.Join(home, "sfeq-diag-"+time.Now().Format("20060102-150405")+".txt")
	if err := os.WriteFile(p, []byte(rep), 0644); err != nil {
		return err
	}
	fmt.Printf("Saved the equalizer report to\n  %s\nSend this file to the developer (for example attach it to a forum post). Bluetooth addresses in it are shortened; it holds no passwords.\n", p)
	return nil
}
