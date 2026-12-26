package main

import (
	"errors"
	"strings"
	"testing"

	"sfeq/internal/eqroute"
)

func TestTouchesStreams(t *testing.T) {
	for cmd, want := range map[string]bool{
		"list": true, "list short": true, "list sink-inputs": true, "list short sink-inputs": true, "move-sink-input 4 sink.sfeq": true,
		"set-sink-input-volume 4 50%": true, "set-sink-input-mute 4 1": true,
		"info": false, "list sinks": false, "list short sinks": false, "list modules": false, "list cards": false, "list source-outputs": false,
		"load-module module-null-sink": false, "unload-module 4": false, "set-sink-volume sink.sfeq 50%": false, "subscribe": false,
	} {
		if got := touchesStreams(strings.Fields(cmd)); got != want {
			t.Errorf("%s: %v", cmd, got)
		}
	}
}

func TestRouteHasOutput(t *testing.T) {
	rules := []eqroute.Match{{Method: "startswith", Arg: "bluez_sink."}}
	sinks := func(names ...string) (res []namedProps) {
		for _, n := range names {
			res = append(res, namedProps{name: n, props: map[string]string{}})
		}
		return res
	}
	for _, c := range []struct {
		name, route string
		rules       []eqroute.Match
		sinks       []namedProps
		want        bool
	}{
		{"it is there", "bta2dp", rules, sinks("sink.deep_buffer", "bluez_sink.00_00_00_00_00_01.a2dp_sink"), true},
		{"it is not", "bta2dp", rules, sinks("sink.deep_buffer", "sink.sfeq"), false},
		{"no route is known", "", rules, nil, true},
		{"no rule is understood", "bta2dp", nil, sinks("sink.deep_buffer"), true},
	} {
		if got := routeHasOutput(c.route, c.rules, c.sinks); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// The user's restart of the sound is what helps then, so it is not refused.
func TestRestartWhileMusicHasNoOutput(t *testing.T) {
	o := restartOps{callState: func() (string, error) { return "none", nil }, pactl: func(a ...string) (string, error) {
		if touchesStreams(a) {
			return "", errNoRouteOutput
		}
		return "", nil
	}}
	if no := restartRefusal(o); no != "" {
		t.Error(no)
	}
	o.pactl = func(...string) (string, error) { return "", errors.New("hangs") }
	if no := restartRefusal(o); no != restartNoAnswer {
		t.Error(no)
	}
}
