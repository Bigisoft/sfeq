package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaskDiagHidesAddressesAndCookie(t *testing.T) {
	in := strings.Join([]string{
		"Name: bluez_card.2C_53_D7_11_22_33",
		"Name: sink.sfeq_bt_2C_53_D7_11_22_33",
		`"btDevices":{"AA:BB:CC:DD:EE:FF":{"codec":"sbc"}}`,
		"api.bluez5.address = \"aa:bb:cc:dd:ee:ff\"",
		"Cookie: 9f2a:00b1c3d4",
		"Host Name: Sailfish-of-someone",
		"time 12:34:56 stays",
		"uuid 0000110b-0000-1000-8000-00805f9b34fb stays",
	}, "\n")
	out := maskDiag(in)
	for _, secret := range []string{"11_22_33", "DD:EE:FF", "dd:ee:ff", "00b1c3d4", "Sailfish-of-someone"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q still in the report:\n%s", secret, out)
		}
	}
	for _, keep := range []string{"bluez_card.2C_53_D7_xx_xx_xx", "sink.sfeq_bt_2C_53_D7_xx_xx_xx", "AA:BB:CC:xx:xx:xx", "12:34:56", "0000110b-0000-1000-8000-00805f9b34fb"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q missing from the report:\n%s", keep, out)
		}
	}
}

func TestDiagReportCollectsEverySection(t *testing.T) {
	d := t.TempDir()
	conf := filepath.Join(d, "xpolicy.conf.d")
	if err := os.MkdirAll(conf, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(conf, "sfeq.conf"), []byte("[stream]\nproperty = media.name@equals:\"sfeq-equalizer\"\ngroup    = internal\n"), 0644)
	_ = os.WriteFile(filepath.Join(d, "os-release"), []byte("NAME=\"Sailfish OS\"\nVERSION_ID=5.0\n"), 0644)
	var ran []string
	run := func(name string, args ...string) (string, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "pactl" && len(args) > 0 && args[0] == "info" {
			return "Default Sink: sink.primary_output\nCookie: abcd:1234\n", nil
		}
		return "out of " + name, nil
	}
	rep := diagReport(diagEnv{
		run:       run,
		log:       func() (string, error) { return "", errors.New("no log yet") },
		files:     []string{filepath.Join(d, "os-release"), filepath.Join(d, "missing")},
		policyDir: conf,
		state:     func() (string, error) { return `{"enabled":true,"compat":false}`, nil },
		env:       []string{"LANG=de_DE.utf8", "HOME=/home/u", "LC_TIME=de_DE.utf8"},
	})
	for _, want := range []string{
		"Sailfish OS", "LANG=de_DE.utf8", "LC_TIME=de_DE.utf8", "Default Sink: sink.primary_output",
		"group    = internal", "sfeq.conf", `"enabled":true`, "no log yet", "missing",
	} {
		if !strings.Contains(rep, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if strings.Contains(rep, "HOME=/home/u") || strings.Contains(rep, "abcd:1234") {
		t.Errorf("report holds what it should not:\n%s", rep)
	}
	for _, want := range []string{"pactl info", "pactl list sinks", "pactl list sink-inputs", "pactl list modules", "pactl list cards"} {
		found := false
		for _, r := range ran {
			if r == want {
				found = true
			}
		}
		if !found {
			t.Errorf("did not run %q (ran %v)", want, ran)
		}
	}
}
