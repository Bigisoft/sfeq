package main

import (
	"os"
	"strings"
	"testing"
)

const privInputs = `Sink Input #31
	Driver: protocol-native.c
	Owner Module: 3
	Client: 40
	Sink: 5
	Sample Specification: s16le 2ch 44100Hz
	Channel Map: front-left,front-right
	Format: pcm, format.sample_format = "\"s16le\""
	Corked: no
	Mute: no
	Volume: front-left: 65536 / 100% / 0.00 dB,   front-right: 65536 / 100% / 0.00 dB
	        balance 0.00
	Properties:
		media.name = "Secret Song Title"
		media.title = "Secret Song Title"
		media.artist = "Secret Artist"
		application.name = "jolla-mediaplayer"
		application.process.binary = "jolla-mediaplayer"
		application.process.user = "secretuser"
		application.process.host = "secrethost"
		application.process.machine_id = "0123456789abcdef0123456789abcdef"
		application.process.session_id = "c7"
		policy.group = "player"
		media.role = "music"
Sink Input #32
	Owner Module: 23
	Sink: 0
	Corked: yes
	Properties:
		media.name = "sfeq-equalizer"
		policy.group = "internal"
`

const privCards = `Card #4
	Name: bluez_card.2C_53_D7_11_22_33
	Driver: module-bluez5-device.c
	Owner Module: 30
	Properties:
		device.description = "Secret Speaker Name"
		bluez.alias = "Secret Speaker Name"
		device.string = "2C:53:D7:11:22:33"
		device.serial = "SERIAL123456"
		device.api = "bluez"
		bluetooth.protocol = "a2dp_sink"
	Profiles:
		a2dp_sink: High Fidelity Playback (A2DP Sink) (sinks: 1, sources: 0, priority: 40, available: yes)
		handsfree_head_unit: Handsfree Head Unit (HFP) (sinks: 1, sources: 1, priority: 30, available: yes)
	Active Profile: a2dp_sink
	Ports:
		speaker-output: Speaker (type: Speaker, priority: 0, latency offset: 0 usec, available)
			Properties:
				port.secret = "x"
`

const privInfo = `Server String: /run/user/100000/pulse/native
Library Protocol Version: 35
Server Protocol Version: 35
Is Local: yes
Client Index: 77
Tile Size: 65472
User Name: secretuser
Host Name: secrethost
Server Name: pulseaudio
Server Version: 17.0
Default Sample Specification: s16le 2ch 48000Hz
Default Channel Map: front-left,front-right
Default Sink: sink.primary_output
Default Source: source.primary_input
Cookie: 9f2a:00b1c3d4
`

func TestDiagReportKeepsOnlyWhatTheDiagnosisNeeds(t *testing.T) {
	d := t.TempDir()
	run := func(name string, args ...string) (string, error) {
		switch strings.Join(append([]string{name}, args...), " ") {
		case "pactl info":
			return privInfo, nil
		case "pactl list sink-inputs":
			return privInputs, nil
		case "pactl list cards":
			return privCards, nil
		}
		return "", nil
	}
	readLog := func() (string, error) {
		return "Dec 25 10:00:01 secrethost sfeq[123]: bluetooth music: Secret Speaker Name: bluez_card.2C_53_D7_11_22_33 switched\n" +
				"Dec 25 10:00:02 secrethost sfeq[123]: home /home/secretuser/.config/sfeq\n", nil
	}
	rep := diagReport(diagEnv{
		run:       run,
		log:       readLog,
		policyDir: d,
		state: func() (string, error) {
			return `{"enabled":true,"btDevices":{"2C:53:D7:11:22:33":{"name":"Secret Speaker Name","codec":"sbc"}},"btDevice":{"addr":"2C:53:D7:11:22:33","name":"Secret Speaker Name","codecNow":"sbc"}}`, nil
		},
		hostname: "secrethost",
		user:     "secretuser",
		home:     "/home/secretuser",
	})
	for _, secret := range []string{
		"Secret Song Title", "Secret Artist", "secretuser", "secrethost", "0123456789abcdef0123456789abcdef",
		"Secret Speaker Name", "SERIAL123456", "11:22:33", "11_22_33", "00b1c3d4", "port.secret",
	} {
		if strings.Contains(rep, secret) {
			t.Errorf("%q is in the report", secret)
		}
	}
	for _, keep := range []string{
		`policy.group = "player"`, `media.role = "music"`, `application.name = "jolla-mediaplayer"`,
		`application.process.binary = "jolla-mediaplayer"`, `media.name = "sfeq-equalizer"`, `policy.group = "internal"`,
		"Corked: no", "Sink: 5", "Owner Module: 23", "Sample Specification: s16le 2ch 44100Hz",
		"bluez_card.2C_53_D7_xx_xx_xx", `device.api = "bluez"`, `bluetooth.protocol = "a2dp_sink"`,
		"handsfree_head_unit: Handsfree Head Unit (HFP)", "Active Profile: a2dp_sink",
		"Default Sink: sink.primary_output", "Server Version: 17.0",
		`"codec":"sbc"`, "switched",
	} {
		if !strings.Contains(rep, keep) {
			t.Errorf("%q is missing from the report", keep)
		}
	}
}

func TestDiagFileIsPrivate(t *testing.T) {
	p, err := writeDiag(t.TempDir(), "report")
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
}
