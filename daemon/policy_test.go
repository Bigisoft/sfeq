package main

import "testing"

const sampleInputs = `Sink Input #7
	Driver: protocol-native.c
	Owner Module: 3
	Client: 12
	Sink: 1
	Corked: no
	Properties:
		media.name = "Music"
		application.name = "jolla-mediaplayer"
		policy.group = "player"
Sink Input #9
	Driver: module-ladspa-sink.c
	Owner Module: 23
	Client: n/a
	Sink: 0
	Corked: yes
	Properties:
		media.name = "sfeq-equalizer"
		media.role = "filter"
		policy.group = "internal"
`

func TestParseInputsReadsSinkCorkAndModule(t *testing.T) {
	ins := parseInputs(sampleInputs)
	if len(ins) != 2 {
		t.Fatalf("want 2 streams, got %d", len(ins))
	}
	if ins[0].id != "7" || ins[0].sink != "1" || ins[0].corked || ins[0].module != "3" || ins[0].props["policy.group"] != "player" {
		t.Errorf("first stream read wrong: %+v", ins[0])
	}
	if ins[1].id != "9" || ins[1].sink != "0" || !ins[1].corked || ins[1].module != "23" {
		t.Errorf("equalizer stream read wrong: %+v", ins[1])
	}
}
