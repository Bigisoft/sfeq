package main

import (
	"slices"
	"testing"
	"time"
)

const lostSinks = `Sink #1
	State: SUSPENDED
	Name: sink.deep_buffer
	Driver: module-droid-card.c
	Owner Module: 4
Sink #4
	State: RUNNING
	Name: sink.null
	Driver: module-null-sink.c
	Owner Module: 9
`

const lostInputs = `Sink Input #17
	Owner Module: 14
	Sink: 4
	Corked: no
	Properties:
		policy.group = "player"
Sink Input #18
	Owner Module: 14
	Sink: 4
	Corked: yes
	Properties:
		policy.group = "player"
Sink Input #19
	Owner Module: 14
	Sink: 4
	Corked: no
	Properties:
		policy.group = "event"
`

func TestStranded(t *testing.T) {
	ins := parseInputs(lostInputs)
	if got := stranded(lostSinks, ins, "bta2dp"); !slices.Equal(got, []string{"17"}) {
		t.Errorf("the playing player on the null sink: %v", got)
	}
	if got := stranded(lostSinks, ins, "ihf"); len(got) != 0 {
		t.Errorf("the policy itself mutes streams on the null sink: hands off: %v", got)
	}
	bt := lostSinks + "Sink #5\n\tName: bluez_sink.00_11_22_AA_BB_EE.a2dp_sink\n\tDriver: module-bluez5-device.c\n"
	if got := stranded(bt, ins, "bta2dp"); len(got) != 0 {
		t.Errorf("the Bluetooth output is there: %v", got)
	}
	call := append(ins, input{id: "20", sink: "1", props: map[string]string{"policy.group": "aliencall"}})
	if got := stranded(lostSinks, call, "bta2dp"); len(got) != 0 {
		t.Errorf("during a call: %v", got)
	}
}

func TestRouteTarget(t *testing.T) {
	if got := routeTarget("Module #12\n\tName: module-policy-enforcement\n\tProperties:\n\t\tpolicy.sink_route.target = \"bta2dp\"\n"); got != "bta2dp" {
		t.Errorf("%q", got)
	}
	if got := routeTarget("Module #12\n"); got != "" {
		t.Errorf("unknown: %q", got)
	}
}

func TestLostOutputPausesThenMoves(t *testing.T) {
	var l lostOutput
	t0 := time.Unix(1000, 0)
	at := func(s int, ids ...string) (bool, []string) { return l.step(ids, t0.Add(time.Duration(s)*time.Second)) }
	if p, m := at(0, "17"); p || len(m) != 0 {
		t.Error("the policy gets a moment to route by itself")
	}
	if p, m := at(5, "17"); !p || len(m) != 0 {
		t.Error("still stranded: pause the players")
	}
	if p, m := at(6, "17"); p || len(m) != 0 {
		t.Error("pause once, and give it time")
	}
	if p, m := at(11, "17"); p || !slices.Equal(m, []string{"17"}) {
		t.Error("a player that cannot be paused goes to the phone's output")
	}
	if p, m := at(16, "17"); p || len(m) != 0 {
		t.Error("one move only")
	}
	at(20)
	if p, _ := at(30, "17"); p {
		t.Error("gone and back: starts anew")
	}
}
