package main

// sfeq --diag: one text file with what is needed to see why the equalizer
// does not work on a phone, saved in the home folder (readable by the
// owner only). It is meant to be posted publicly, so it keeps only an
// allowlist of what the diagnosis needs from the sound service's output
// (no song titles, user, host, machine or session ids, device names or
// serials), masks Bluetooth addresses (the first three bytes, the maker,
// stay), leaves device names out of the state and the log, reads the log
// without the host name and, as a backstop, replaces the host name, the
// user name and the home path wherever they still appear.

import (
	"context"
	"encoding/json"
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
	// replaced wherever they still appear
	hostname, user, home string
}

// lines of `pactl info` the diagnosis needs
var diagInfoKeys = map[string]bool{"Server Name": true, "Server Version": true, "Default Sample Specification": true,
	"Default Channel Map": true, "Default Sink": true, "Default Source": true}

// "Key: value" lines of pactl list blocks the diagnosis needs
var diagTopKeys = map[string]bool{"State": true, "Name": true, "Driver": true, "Owner Module": true, "Sink": true,
	"Source": true, "Corked": true, "Mute": true, "Sample Specification": true, "Channel Map": true,
	"Active Port": true, "Active Profile": true, "Argument": true, "Flags": true, "Properties": true,
	"Profiles": true, "Ports": true}

// properties the diagnosis needs
var diagProps = map[string]bool{"media.role": true, "application.name": true, "application.process.binary": true,
	"device.api": true, "device.master_device": true, "device.class": true, "device.bus": true,
	"bluetooth.protocol": true, "bluetooth.codec": true, "api.bluez5.codec": true, "api.bluez5.profile": true}

// properties that hold a Bluetooth device's own name, masked everywhere
var diagNameProps = map[string]bool{"device.description": true, "bluez.alias": true, "device.alias": true,
	"bluez.name": true, "device.product.name": true}

var (
	reDiagHeader = regexp.MustCompile(`^(Sink|Sink Input|Source|Source Output|Card|Module|Client) #\d+$`)
	reDiagProp   = regexp.MustCompile(`^([A-Za-z0-9._-]+) = "(.*)"$`)
)

// filterPactl keeps the allowlisted lines of pactl output and returns the
// Bluetooth device names it saw, to be masked elsewhere too.
func filterPactl(out string) (string, []string) {
	var b strings.Builder
	var names []string
	section, bluez := "", false
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, " ") {
			continue // continuation lines (volume balance)
		}
		depth := len(l) - len(strings.TrimLeft(l, "\t"))
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		key, _, _ := strings.Cut(t, ":")
		keep := false
		switch depth {
		case 0:
			if reDiagHeader.MatchString(t) {
				keep, section, bluez = true, "", false
			} else {
				keep = diagInfoKeys[key]
			}
		case 1:
			section = key
			keep = diagTopKeys[key]
			if key == "Name" && strings.Contains(t, "bluez") {
				bluez = true
			}
		case 2:
			switch section {
			case "Properties":
				if m := reDiagProp.FindStringSubmatch(t); m != nil {
					k, v := m[1], m[2]
					if diagNameProps[k] && bluez && v != "" {
						names = append(names, v)
					}
					keep = diagProps[k] || strings.HasPrefix(k, "policy.") ||
						k == "media.name" && (v == eqStreamName || strings.HasPrefix(v, "LADSPA"))
				}
			case "Profiles", "Ports":
				keep = true
			}
		}
		if keep {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String(), names
}

// maskStateNames replaces every "name" in the state JSON and returns them.
func maskStateNames(js string) (string, []string) {
	var v any
	if json.Unmarshal([]byte(js), &v) != nil {
		return js, nil
	}
	var names []string
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, c := range t {
				if s, ok := c.(string); ok && k == "name" {
					if s != "" {
						names = append(names, s)
					}
					t[k] = "(device name left out)"
					continue
				}
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	b, err := json.Marshal(v)
	if err != nil {
		return js, names
	}
	return string(b), names
}

func diagReport(e diagEnv) string {
	var b strings.Builder
	sec := func(title, body string) {
		fmt.Fprintf(&b, "\n===== %s =====\n%s\n", title, strings.TrimRight(body, "\n"))
	}
	var names []string
	// the host name, user and home path can only appear in the state and
	// the log (the pactl output is filtered, the files are system files;
	// Sailfish's default host name also appears in os-release)
	personal := func(t string) string {
		for _, r := range [][2]string{{e.home, "(home)"}, {e.user, "(user)"}, {e.hostname, "(host)"}} {
			if len(r[0]) >= 2 {
				t = strings.ReplaceAll(t, r[0], r[1])
			}
		}
		return t
	}
	cmd := func(title, name string, args ...string) {
		out, err := e.run(name, args...)
		if name == "pactl" {
			var n []string
			out, n = filterPactl(out)
			names = append(names, n...)
		}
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
	} else {
		var n []string
		st, n = maskStateNames(st)
		names = append(names, n...)
		st = personal(st)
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
	logOut, err := e.run("journalctl", "--user", "-u", "sfeq.service", "-n", "300", "--no-pager", "--no-hostname")
	if err != nil { // an older journalctl without --no-hostname: messages only
		logOut, err = e.run("journalctl", "--user", "-u", "sfeq.service", "-n", "300", "--no-pager", "-o", "cat")
	}
	if err != nil {
		logOut += fmt.Sprintf("\n(could not read the log: %v)", err)
	}
	sec("equalizer service log (last 300 lines)", personal(logOut))
	text := b.String()
	// Bluetooth device names seen anywhere are left out everywhere
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	for _, n := range names {
		if len(n) >= 3 {
			text = strings.ReplaceAll(text, n, "(device name)")
		}
	}
	return maskDiag(text)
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
	host, _ := os.Hostname()
	user := os.Getenv("USER")
	if user == "" {
		user = filepath.Base(home)
	}
	rep := diagReport(diagEnv{
		run:       diagRun,
		files:     []string{"/etc/os-release", "/etc/hw-release"},
		policyDir: filepath.Dir(policyFile),
		state:     diagState,
		env:       os.Environ(),
		hostname:  host,
		user:      user,
		home:      home,
	})
	p, err := writeDiag(home, rep)
	if err != nil {
		return err
	}
	fmt.Printf("Saved the equalizer report to\n  %s\n", p)
	fmt.Println("It holds the phone model, the OS version, the sound setup and the equalizer's log, with Bluetooth addresses shortened and names left out; look it over before you share it.")
	return nil
}

// writeDiag saves the report as a new file readable by its owner only.
func writeDiag(dir, rep string) (string, error) {
	p := filepath.Join(dir, "sfeq-diag-"+time.Now().Format("20060102-150405")+".txt")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(rep); err != nil {
		f.Close()
		return "", err
	}
	return p, f.Close()
}
