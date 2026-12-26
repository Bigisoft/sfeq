package main

// Music without an output.
//
// Before a change of route the audio policy takes all music streams off their
// output and puts them on the new one in the same step. When the new route has
// no output, as with Bluetooth headphones whose music profile fails to start,
// the streams stay without one until the next change of route. The sound
// service ends as soon as such a stream is listed, moved or set: it reads the
// output of the stream, and there is none.
//
// The sound server module puts such streams back before anybody is answered
// (guard.go), but it is only for the sound services it was compared with.
// Without it nothing here touches the streams while the route the policy last
// chose has no output. The route is in the policy module's properties and the
// outputs are in `pactl list sinks`; neither question touches a stream.

import (
	"errors"
	"log"
	"strings"
	"sync/atomic"

	"sfeq/internal/eqroute"
)

var errNoRouteOutput = errors.New("the music has no output just now, its streams are left alone")

// touchesStreams: a pactl call that reads or changes streams.
func touchesStreams(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch {
	case args[0] == "list":
		last := args[len(args)-1]
		return len(args) == 1 || last == "short" || last == "sink-inputs"
	case strings.HasPrefix(args[0], "move-sink-input"), strings.HasPrefix(args[0], "set-sink-input-"):
		return true
	}
	return false
}

// routeHasOutput: does one of the outputs fit the route's rule? True also
// when that cannot be told.
func routeHasOutput(route string, rules []eqroute.Match, sinks []namedProps) bool {
	if route == "" || len(rules) == 0 {
		return true
	}
	for _, s := range sinks {
		for _, m := range rules {
			if m.Fits(s.name, s.props) {
				return true
			}
		}
	}
	return false
}

var noOutputSaid atomic.Bool

// musicHasOutput asks the sound service: nil when the streams may be touched.
func musicHasOutput() error {
	mods, err := looks.list("modules")
	if err != nil {
		return err // it hangs, perhaps with the very change that fails
	}
	if _, ok := guardLoaded(mods); ok {
		return nil
	}
	return routeWithOutput(mods)
}

// routeWithOutput is musicHasOutput without the module.
func routeWithOutput(mods string) error {
	route := routeTarget(mods)
	rules := eqroute.Phone.Outputs(route)
	if len(rules) == 0 {
		return nil
	}
	sinksOut, err := looks.list("sinks")
	if err != nil {
		return err
	}
	ok := routeHasOutput(route, rules, sinkProps(sinksOut))
	if !ok && !noOutputSaid.Swap(true) {
		log.Printf("the route %s has no output: the streams are left alone until it has one", route)
	} else if ok && noOutputSaid.Swap(false) {
		log.Printf("the music has an output again")
	}
	if !ok {
		return errNoRouteOutput
	}
	return nil
}

// routeGuard is musicHasOutput; set at the start, as it asks through the same
// door it guards.
var routeGuard func() error

func init() { routeGuard = musicHasOutput }
