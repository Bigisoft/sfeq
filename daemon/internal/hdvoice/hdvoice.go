// Package hdvoice says how the sound service loads its Bluetooth module with
// wideband speech (mSBC) switched on.
//
// Sailfish's start file includes CustomPA instead of its own line when that
// file exists. The package ships CustomPA as a link to File, which only
// exists while HD voice is on: otherwise the link leads nowhere, and the
// phone uses its own line, whatever that is in its version of Sailfish. File
// is that same line with only enable_msbc changed. It belongs to root, as it
// is read by the sound service of every user; the root helper writes it when
// the equalizer service asks (see internal/forget), and reads nothing from
// the request but on or off.
//
// A path in a home directory cannot do this: PulseAudio knows no variables in
// its start files.
package hdvoice

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	SystemPA = "/etc/pulse/default_sailfish.pa"
	CustomPA = "/etc/pulse/bluez5_discover_custom.pa"
	File     = "/var/lib/sfeq/bluez5-hdvoice.pa"

	// the names of the requests in forget.RequestDir
	On  = "hdvoice-on"
	Off = "hdvoice-off"
)

var reLine = regexp.MustCompile(`^load-module module-bluez5-discover((?: [a-z0-9_]+=[A-Za-z0-9_.-]+)*)$`)

// Content is File for this phone's start file, false: it is not built as
// expected, so HD voice cannot be switched on here.
func Content(systemPA string) (string, bool) {
	custom, own, line := false, false, ""
	fail, failThere := true, true // what PulseAudio does with a line that fails
	for _, l := range strings.Split(systemPA, "\n") {
		switch l = strings.Join(strings.Fields(l), " "); {
		case l == ".fail", l == ".nofail":
			fail = l == ".fail"
		case l == ".ifexists "+CustomPA:
			custom = true
		case custom && l == ".else":
			own = true
		case l == ".endif":
			custom, own = false, false
		case strings.Contains(l, "module-bluez5-discover") && !strings.HasPrefix(l, "#"):
			if !own || line != "" {
				return "", false
			}
			line, failThere = l, fail
		}
	}
	m := reLine.FindStringSubmatch(line)
	if m == nil || strings.Count(m[1], " enable_msbc=") != 1 || !strings.Contains(m[1]+" ", " enable_msbc=false ") {
		return "", false
	}
	line = strings.TrimSpace(strings.Replace(line+" ", " enable_msbc=false ", " enable_msbc=true ", 1))
	// .nofail: the phone must have sound even if this ever does not load.
	// After it, what holds for the rest of the phone's start file
	after := ""
	if failThere {
		after = ".fail\n"
	}
	return "# sfeq: Bluetooth HD voice is on. This phone's own line with mSBC\n.nofail\n" + line + "\n" + after, true
}

// Set writes or removes file. It is taken away too when it cannot be right.
func Set(on bool, systemPA, file string) error {
	b, err := os.ReadFile(systemPA)
	want, ok := Content(string(b))
	if !on || err != nil || !ok {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if have, err := os.ReadFile(file); err == nil && string(have) == want {
		return nil // its time says since when it is on
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".hdvoice-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(want)
	if err == nil {
		err = tmp.Chmod(0644)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
