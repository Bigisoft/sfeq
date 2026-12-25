package main

import (
	"slices"
	"testing"
	"time"
)

const sampleSinks = `Sink #0
	State: RUNNING
	Name: sink.deep_buffer
	Driver: module-droid-sink.c
	Owner Module: 4
	Properties:
		device.description = "Phone"
Sink #5
	State: RUNNING
	Name: sink.sfeq
	Driver: module-ladspa-sink.c
	Owner Module: 23
	Properties:
		device.master_device = "sink.deep_buffer"
Sink #8
	State: IDLE
	Name: sink.sfeq_bt_AA_BB_CC_DD_EE_FF
	Driver: module-ladspa-sink.c
	Owner Module: 31
	Properties:
		device.master_device = "bluez_sink.AA_BB_CC_DD_EE_FF.a2dp_sink"
`

func TestParseSinks(t *testing.T) {
	sk := parseSinks(sampleSinks)
	if len(sk) != 3 {
		t.Fatalf("want 3 sinks, got %d: %+v", len(sk), sk)
	}
	want := sinkInfo{idx: "5", name: "sink.sfeq", master: "sink.deep_buffer", module: "23"}
	if sk[1] != want {
		t.Errorf("got %+v, want %+v", sk[1], want)
	}
	if sk[0].master != "" || sk[0].module != "4" {
		t.Errorf("droid sink read wrong: %+v", sk[0])
	}
}

func TestStalledEqs(t *testing.T) {
	sk := parseSinks(sampleSinks)
	eqIn := func(module string, corked bool) input {
		return input{id: "e" + module, sink: "0", module: module, corked: corked,
			props: map[string]string{"media.name": "sfeq-equalizer"}}
	}
	player := func(sink string, corked bool) input {
		return input{id: "p" + sink, sink: sink, corked: corked, props: map[string]string{"policy.group": "player"}}
	}
	for _, c := range []struct {
		name string
		ins  []input
		want []string
	}{
		{"playing, equalizer stream running", []input{eqIn("23", false), player("5", false)}, nil},
		{"idle: both corked is normal", []input{eqIn("23", true), player("5", true)}, nil},
		{"nothing on the equalizer", []input{eqIn("23", true)}, nil},
		{"equalizer stream corked while music plays", []input{eqIn("23", true), player("5", false)}, []string{"sink.sfeq"}},
		{"equalizer stream gone while music plays", []input{player("5", false)}, []string{"sink.sfeq"}},
		{"Bluetooth instance stalled", []input{eqIn("23", false), eqIn("31", true), player("8", false)}, []string{"sink.sfeq_bt_AA_BB_CC_DD_EE_FF"}},
	} {
		got := stalledEqs(sk, c.ins)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStallWatchNeedsTwoLooks(t *testing.T) {
	var w stallWatch
	t0 := time.Unix(1000, 0)
	if got := w.see([]string{"sink.sfeq"}, t0); got != nil {
		t.Fatalf("first look must not release: %v", got)
	}
	if got := w.see([]string{"sink.sfeq"}, t0.Add(time.Second)); got != nil {
		t.Fatalf("a second look too soon must not release: %v", got)
	}
	if got := w.see([]string{"sink.sfeq"}, t0.Add(3*time.Second)); !slices.Equal(got, []string{"sink.sfeq"}) {
		t.Fatalf("stalled on two looks 3 s apart: want release, got %v", got)
	}
	// recovered in between: starts over
	w = stallWatch{}
	w.see([]string{"sink.sfeq"}, t0)
	w.see(nil, t0.Add(2*time.Second))
	if got := w.see([]string{"sink.sfeq"}, t0.Add(4*time.Second)); got != nil {
		t.Fatalf("a stall that cleared must start over: %v", got)
	}
}

func TestRouteGateReleasesWhenTurnedOff(t *testing.T) {
	var g routeGate
	if rel, reset := g.step(true); rel || !reset {
		t.Errorf("turned on: want reset, no release; got release=%v reset=%v", rel, reset)
	}
	if rel, reset := g.step(true); rel || reset {
		t.Errorf("stays on: nothing to do; got release=%v reset=%v", rel, reset)
	}
	if rel, reset := g.step(false); !rel || reset {
		t.Errorf("turned off: want release; got release=%v reset=%v", rel, reset)
	}
	if rel, _ := g.step(false); rel {
		t.Errorf("stays off: release only once")
	}
}
