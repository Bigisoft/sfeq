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

// usableOutput: a sink the equalizer may play on: none of ours, not a
// Bluetooth sink (those get their own instance), not a null sink.
func usableOutput(k shortSink) bool {
	return !strings.HasPrefix(k.name, eqSink) && !strings.HasPrefix(k.name, "bluez_sink.") &&
		!strings.Contains(k.driver, "null") && !strings.Contains(k.name, "null") &&
		!strings.Contains(k.driver, "ladspa")
}

// discoverMaster picks the output to load the equalizer on: the sink the
// policy puts a media or game stream on right now, else the one it uses for
// media by its own rules (media, "" if unknown), else the default sink,
// else the main droid output by name (primary output) or the first droid
// output that is not a special-purpose one. "" when there is none.
func discoverMaster(sk []shortSink, ins []input, def, media string) string {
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
	for _, want := range []string{media, def} {
		for _, k := range sk {
			if k.name == want && usableOutput(k) {
				return k.name
			}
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
	media := ""
	if long, err := pactl("list", "sinks"); err == nil {
		for _, t := range policyTexts() {
			if p := mediaProperty(t); p != "" {
				media = mediaOutput(long, p)
			}
		}
	}
	return discoverMaster(parseShortSinks(out), inputs(), parseDefaultSink(info), media)
}

var reMediaVar = regexp.MustCompile(`(?m)^\s*output_media_latency\s*=\s*([A-Za-z0-9._-]+)`)

// mediaProperty is the sink property by which the policy finds its media
// output, from its variable for it.
func mediaProperty(conf string) string {
	if m := reMediaVar.FindStringSubmatch(conf); m != nil {
		return m[1]
	}
	return ""
}

// mediaOutput is the sink that has this property set in `pactl list sinks`.
func mediaOutput(out, prop string) string {
	name := ""
	for _, l := range strings.Split(out, "\n") {
		t := strings.TrimSpace(l)
		if n, ok := strings.CutPrefix(t, "Name: "); ok {
			name = n
		} else if t == prop+` = "true"` {
			return name
		}
	}
	return ""
}

// phoneOutput is the phone's own output: the one the equalizer plays on, or
// the one found now. Not the default sink, which is a null sink on the Jolla
// Phone.
func phoneOutput() string {
	if m := master(); m != "" {
		return m
	}
	return findMaster()
}
