package forget

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestServe(t *testing.T) {
	req, res := t.TempDir(), t.TempDir()
	good, _ := Name("99:99:99:99:99:99", "00:11:22:AA:BB:EE")
	bad, _ := Name("99:99:99:99:99:99", "00:11:22:AA:BB:CC")
	full, _ := Name("99:99:99:99:99:99", "00:11:22:AA:BB:DD")
	folder, _ := Name("99:99:99:99:99:99", "00:11:22:AA:BB:DE")
	for n, body := range map[string]string{good: "", bad: "", full: "rm -rf", "notes.txt": "", good + ".tmp": "", "switch-on": "", "switch-off": "x"} {
		if err := os.WriteFile(filepath.Join(req, n), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(req, folder), 0755); err != nil {
		t.Fatal(err)
	}
	var asked, logged, switched []string
	err := Serve(req, res, func(a, d string) (string, error) {
		asked = append(asked, d)
		if d == "00:11:22:AA:BB:CC" {
			return Refused, errors.New("an unknown format")
		}
		return Done, nil
	}, map[string]func() error{
		"switch-on":  func() error { switched = append(switched, "on"); return nil },
		"switch-off": func() error { switched = append(switched, "off"); return nil },
	}, func(f string, a ...any) { logged = append(logged, f) })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(switched, []string{"on"}) {
		t.Errorf("a request with something in it is none: %v", switched)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"00:11:22:AA:BB:CC", "00:11:22:AA:BB:EE"}) {
		t.Errorf("asked for %v", asked)
	}
	if ents, _ := os.ReadDir(req); len(ents) != 0 {
		t.Errorf("left behind, so the helper would start over and over: %v", ents)
	}
	for n, want := range map[string]string{good: Done, bad: Refused} {
		if b, _ := os.ReadFile(filepath.Join(res, n)); strings.TrimSpace(string(b)) != want {
			t.Errorf("answer %q, want %q", b, want)
		}
	}
	if ents, _ := os.ReadDir(res); len(ents) != 2 {
		t.Errorf("answers: %v", ents)
	}
}

func TestDisconnected(t *testing.T) {
	v := dbus.MakeVariant
	const dev = "/org/bluez/hci1/dev_00_11_22_AA_BB_EE"
	objs := func(paired, connected any, more ...dbus.ObjectPath) Objects {
		o := Objects{
			"/org/bluez/hci0": {"org.bluez.Adapter1": {"Address": v("99:99:99:99:99:98")}},
			"/org/bluez/hci1": {"org.bluez.Adapter1": {"Address": v("99:99:99:99:99:99")}},
			dev: {"org.bluez.Device1": {"Address": v("00:11:22:AA:BB:EE"), "Paired": v(paired), "Connected": v(connected),
				"Adapter": v(dbus.ObjectPath("/org/bluez/hci1"))}},
		}
		for _, p := range more {
			o[p] = map[string]map[string]dbus.Variant{"org.bluez.MediaTransport1": {}}
		}
		return o
	}
	const a, d = "99:99:99:99:99:99", "00:11:22:AA:BB:EE"
	for _, c := range []struct {
		name    string
		objs    Objects
		adapter string
		want    bool
	}{
		{"away", objs(true, false), a, true},
		{"connected", objs(true, true), a, false},
		{"a music channel still exists", objs(true, false, dev+"/sep1/fd0"), a, false},
		{"another device's channel", objs(true, false, "/org/bluez/hci1/dev_00_11_22_AA_BB_CC/fd0"), a, true},
		{"not paired", objs(false, false), a, false},
		{"state unknown", objs(true, "?"), a, false},
		{"another adapter's device", objs(true, false), "99:99:99:99:99:98", false},
		{"unknown adapter", objs(true, false), "00:00:00:00:00:00", false},
		{"BlueZ knows nothing", Objects{}, a, false},
	} {
		if got := Disconnected(c.objs, c.adapter, d); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestServeAlsoAnswersWhatCameMeanwhile(t *testing.T) {
	req, res := t.TempDir(), t.TempDir()
	first, _ := Name("99:99:99:99:99:99", "00:11:22:AA:BB:EE")
	late, _ := Name("99:99:99:99:99:99", "00:11:22:AA:BB:CC")
	stuck := filepath.Join(req, "folder")
	_ = os.WriteFile(filepath.Join(req, first), nil, 0600)
	_ = os.MkdirAll(filepath.Join(stuck, "x"), 0700) // cannot be removed
	old := filepath.Join(res, "000000000000-000000000000")
	_ = os.WriteFile(old, []byte("done\n"), 0600)
	_ = os.Chtimes(old, time.Unix(1000, 0), time.Unix(1000, 0))
	n := 0
	if err := Serve(req, res, func(string, string) (string, error) {
		if n++; n == 1 {
			_ = os.WriteFile(filepath.Join(req, late), nil, 0600)
		}
		return Done, nil
	}, nil, t.Logf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(res, late)); n != 2 || err != nil {
		t.Errorf("%d answers, %v", n, err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("old answers pile up")
	}
}

func TestServeFindsARequestBehindJunk(t *testing.T) {
	req, res := t.TempDir(), t.TempDir()
	for i := 0; i < 3*maxRequests; i++ {
		_ = os.WriteFile(filepath.Join(req, strings.Repeat("0", i+1)), nil, 0600)
	}
	good, _ := Name("99:99:99:99:99:99", "FF:11:22:AA:BB:EE")
	_ = os.WriteFile(filepath.Join(req, good), nil, 0600)
	n := 0
	_ = Serve(req, res, func(string, string) (string, error) { n++; return Done, nil }, nil, t.Logf)
	if ents, _ := os.ReadDir(req); n != 1 || len(ents) != 0 {
		t.Errorf("%d answers, %d left", n, len(ents))
	}
}
