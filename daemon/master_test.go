package main

import "testing"

func TestDiscoverMaster(t *testing.T) {
	sk := []shortSink{
		{"0", "sink.primary_output", "module-droid-sink.c"},
		{"1", "sink.deep_buffer", "module-droid-sink.c"},
		{"2", "sink.fast", "module-droid-sink.c"},
		{"3", "sink.null", "module-null-sink.c"},
		{"4", "sink.sfeq", "module-ladspa-sink.c"},
		{"5", "bluez_sink.AA_BB.a2dp_sink", "module-bluez5-device.c"},
	}
	player := func(sink string) input {
		return input{id: "p", sink: sink, props: map[string]string{"policy.group": "player"}}
	}
	alarm := input{id: "a", sink: "2", props: map[string]string{"policy.group": "alarm"}}
	for _, c := range []struct {
		name string
		sk   []shortSink
		ins  []input
		def  string
		med  string // the output the policy uses for media
		want string
	}{
		{"where the policy puts media wins", sk, []input{player("0")}, "sink.deep_buffer", "", "sink.primary_output"},
		{"Jolla: media on deep_buffer", sk, []input{player("1")}, "sink.primary_output", "", "sink.deep_buffer"},
		{"media on the equalizer or Bluetooth does not tell", sk, []input{player("4"), player("5")}, "sink.deep_buffer", "", "sink.deep_buffer"},
		{"other groups do not tell", sk, []input{alarm}, "sink.deep_buffer", "", "sink.deep_buffer"},
		{"nothing plays: the default sink", sk, nil, "sink.primary_output", "", "sink.primary_output"},
		{"default is the null sink: detected main output", sk, nil, "sink.null", "", "sink.primary_output"},
		{"default is Bluetooth: detected main output", sk, nil, "bluez_sink.AA_BB.a2dp_sink", "", "sink.primary_output"},
		{"only special droid sinks besides one", []shortSink{{"0", "sink.fast", "module-droid-sink.c"}, {"1", "sink.main", "module-droid-sink.c"}}, nil, "", "", "sink.main"},
		{"nothing usable", []shortSink{{"3", "sink.null", "module-null-sink.c"}}, nil, "", "", ""},
		{"nothing plays: the output the policy uses for media", sk, nil, "sink.null", "sink.deep_buffer", "sink.deep_buffer"},
		{"a playing stream beats it", sk, []input{player("0")}, "sink.null", "sink.deep_buffer", "sink.primary_output"},
	} {
		if got := discoverMaster(c.sk, c.ins, c.def, c.med); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestParseDefaultSink(t *testing.T) {
	out := "Server String: /run/user/100000/pulse/native\nDefault Sink: sink.primary_output\nDefault Source: source.primary_input\n"
	if got := parseDefaultSink(out); got != "sink.primary_output" {
		t.Errorf("got %q", got)
	}
	if got := parseDefaultSink("nothing"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}
