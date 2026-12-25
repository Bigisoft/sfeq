package main

// Finding the phone's own output at run time, for phones where the
// start-time line in zz-sfeq.pa (written for the sink current Jolla phones
// play media on) could not load the equalizer. A .pa file runs before any
// stream exists, so it cannot see where the policy puts media; the service
// can.

import (
	"regexp"
	"strings"
)

type shortSink struct{ idx, name, driver string }

func parseShortSinks(out string) []shortSink {
	var res []shortSink
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) >= 3 {
			res = append(res, shortSink{f[0], f[1], f[2]})
		}
	}
	return res
}

var reDefaultSink = regexp.MustCompile(`(?m)^Default Sink: (\S+)`)

// parseDefaultSink reads `pactl info` (C locale).
func parseDefaultSink(out string) string {
	if m := reDefaultSink.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

var reSpecialSink = regexp.MustCompile(`(?i)fast|low_latency|voip|raw|offload|mmap|haptic|call|incall|hfp|usb`)

// usableOutput: a sink the equalizer may play on: not an equalizer, not a
// Bluetooth sink (those get their own instance), not a null sink.
func usableOutput(k shortSink) bool {
	return !isEqSinkName(k.name) && !strings.HasPrefix(k.name, "bluez_sink.") &&
		!strings.Contains(k.driver, "null") && !strings.Contains(k.name, "null") &&
		!strings.Contains(k.driver, "ladspa")
}

// discoverMaster picks the output to load the equalizer on: the sink the
// policy puts a media or game stream on right now, else the default sink,
// else the main droid output by name (primary output) or the first droid
// output that is not a special-purpose one. "" when there is none.
func discoverMaster(sk []shortSink, ins []input, def string) string {
	byIdx := map[string]shortSink{}
	for _, k := range sk {
		byIdx[k.idx] = k
	}
	for _, in := range ins {
		if isEqStream(in) || !eqGroups[in.props["policy.group"]] {
			continue
		}
		if k, ok := byIdx[in.sink]; ok && usableOutput(k) {
			return k.name
		}
	}
	for _, k := range sk {
		if k.name == def && usableOutput(k) {
			return k.name
		}
	}
	for _, want := range []string{"sink.primary_output", "sink.primary"} {
		for _, k := range sk {
			if k.name == want {
				return k.name
			}
		}
	}
	for _, k := range sk {
		if strings.Contains(k.driver, "droid") && strings.HasPrefix(k.name, "sink.") && usableOutput(k) && !reSpecialSink.MatchString(k.name) {
			return k.name
		}
	}
	return ""
}

// findMaster asks the sound service.
func findMaster() string {
	out, err := pactl("list", "short", "sinks")
	if err != nil {
		return ""
	}
	info, _ := pactl("info")
	return discoverMaster(parseShortSinks(out), inputs(), parseDefaultSink(info))
}
