package eqroute

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// a policy as phones have it, written for this test
const mainConf = `
[variable]
output_equals = "true"
media = droid.output.media
low = droid.output.fast   # comment
port_change = delayed_port_change
wait = 100

[group]
name   = internal
flags  = nopolicy
sink   = sink.null
source = source.null.monitor

[device]
type  = ihf
sink  = $media@equals:$output_equals
ports = $low@equals:$output_equals->output-speaker
flags = refresh_always, $port_change
delay = $wait

[device]
type  = ihfandheadset
sink  = $media@equals:$output_equals

[device]
type   = headset
source = droid.input.external@equals:"true"

[device]
type  = headset
sink  = $media@equals:$output_equals
flags = disable_notify

[device]
type  = headsetforcall
sink  = $low@equals:$output_equals

[device]
type  = ihfforalien
sink  = $media@equals:$output_equals

[device]
type  = earpiece
sink  = $low@equals:$output_equals

[device]
type  = bta2dp
sink  = startswith:"bluez_sink"
`

func files(texts ...string) []string { return texts }

func TestContentTakesTheSpeakerAndWiredRules(t *testing.T) {
	text, m, err := Content(files(mainConf))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Match{"droid.output.media", "equals", "true"}); m != want {
		t.Errorf("phone's output: %+v, want %+v", m, want)
	}
	want := `[device]
type = ihf
sink = sfeq.route@equals:"true"
ports = $low@equals:$output_equals->output-speaker
flags = refresh_always, $port_change
delay = $wait

[device]
type = ihfandheadset
sink = sfeq.route@equals:"true"

[device]
type = headset
sink = sfeq.route@equals:"true"
flags = disable_notify

[group]
name = sfeqroute
flags  = nopolicy
sink   = sink.null
source = source.null.monitor

[stream]
property = media.name@equals:"sfeq-equalizer"
group = internal

[stream]
property = media.name@equals:"Remapped Stream"
group = sfeqroute
`
	if _, body, _ := strings.Cut(text, "\n\n"); body != want {
		t.Errorf("got\n%s\nwant\n%s", body, want)
	}
	if again, _, _ := Content(files(mainConf)); again != text {
		t.Error("not the same twice")
	}
}

func TestContentFollowsLaterFiles(t *testing.T) {
	// a later file changes a variable and one rule
	text, m, err := Content(files(mainConf, "[variable]\nmedia = droid.output.deep\n[device]\ntype=headset\nsink=$low@equals:\"true\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Prop != "droid.output.deep" {
		t.Errorf("the last value of a variable counts: %+v", m)
	}
	if strings.Contains(text, "type = headset\n") {
		t.Error("headset plays on another output there: not ours to change")
	}
}

func TestContentRefusesWhatItDoesNotKnow(t *testing.T) {
	for name, conf := range map[string]string{
		"nothing":              "",
		"no speaker rule":      strings.Replace(mainConf, "type  = ihf\n", "type  = other\n", 1),
		"unknown key":          strings.Replace(mainConf, "delay = $wait", "wait = $wait", 1),
		"loads a module":       strings.Replace(mainConf, "delay = $wait", "module = module-x", 1),
		"unknown section":      mainConf + "[thing]\nname=x\n",
		"undefined variable":   strings.Replace(mainConf, "media = droid.output.media", "", 1),
		"variable in a circle": strings.Replace(mainConf, "media = droid.output.media", "media = $media", 1),
		"no internal group":    strings.Replace(mainConf, "= internal", "= inner", 1),
		"internal has policy":  strings.Replace(mainConf, "= nopolicy", "= limit_volume", 1),
		"long line":            strings.Replace(mainConf, "output-speaker", strings.Repeat("x", 600), 1),
		"broken line":          strings.Replace(mainConf, "delay = $wait", "delay", 1),
		"open quote":           strings.Replace(mainConf, "delay = $wait", `delay = "1`, 1),
		"control character":    strings.Replace(mainConf, "delay = $wait", "delay = \x01", 1),
		"speaker by method":    strings.Replace(mainConf, "sink  = $media@equals", "sink  = $media@like", 1),
		"speaker is bluetooth": strings.Replace(mainConf, "sink  = $media@equals:$output_equals", `sink  = startswith:"bluez_sink"`, 1),
	} {
		if text, _, err := Content(files(conf)); err == nil {
			t.Errorf("%s: got a rule\n%s", name, text)
		}
	}
}

// The policy takes the first [stream] rule that fits, and a later rule for the
// same name only changes the group of that one. Were the equalizer's own stream
// in a group with an output, the policy would move it into the equalizer.
func TestOwnStreamsMustBeLeftAlone(t *testing.T) {
	stream := func(s string) string { return mainConf + "[stream]\n" + s + "\ngroup = player\n" }
	for name, s := range map[string]string{
		"of a program":           "exe = x",
		"of a program, any name": "exe = x\nproperty = media.name@matches:.*",
		"of a client":            "client = x",
		"of a user":              "user = 0",
		"another name":           `name = "output of sink."`,
		"another start":          `property = media.name@startswith:"Simultaneous output on"`,
		"another property":       `property = event.id@matches:"x"`,
		"another role":           `property = media.role@equals:"x"`,
	} {
		if _, _, err := Content(files(stream(s))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := Content(files(mainConf + "[stream]\nproperty = media.name@equals:\"sfeq-equalizer\"\ngroup = internal\n")); err != nil {
		t.Errorf("our own policy file: %v", err)
	}
	for name, s := range map[string]string{
		"everything":        "flags = x",
		"ours by name":      `property = media.name@equals:"sfeq-equalizer"`,
		"ours, of anyone":   "exe = x\nproperty = media.name@equals:\"sfeq-equalizer\"",
		"a plain output's":  `name = "Remapped Stream"`,
		"the start of it":   `property = media.name@startswith:"sfeq"`,
		"the plain outputs": `property = media.name@startswith:"Remapped"`,
		"a pattern":         `property = media.name@matches:"x"`,
		"its role":          `property = media.role@equals:"filter"`,
		"by a variable":     "property = $media_role@equals:$f\n[variable]\nmedia_role = media.role\nf = filter\n[stream]\nexe=x",
		"on one output":     "sink = x\nproperty = media.name@equals:\"sfeq-equalizer\"",
		"unknown setting":   "exe = x\nthing = y",
	} {
		if _, _, err := Content(files(stream(s))); err == nil {
			t.Errorf("%s: not noticed", name)
		}
	}
}

// The files of the package fit together: what the rule needs is in the start
// file, in the words that the check without the helper looks for.
func TestTheFilesOfThePackage(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	pa := read("config/zz-sfeq.pa")
	if err := startFiles(system, pa); err != nil {
		t.Errorf("start file: %v", err)
	}
	for _, s := range []string{MainSink, PlainSink, LastSink} {
		if !regexp.MustCompile(`(?m)^load-module .* sink_name=` + regexp.QuoteMeta(s) + ` .*` + regexp.QuoteMeta(Property) + `=true`).MatchString(pa) {
			t.Errorf("%s is not loaded with the property", s)
		}
	}
	for _, f := range []string{"config/sfeq-route-check.service", "rpm/sfeq.spec"} {
		m := regexp.MustCompile(`grep -qs ["']([^"']+)["']`).FindAllStringSubmatch(read(f), -1)
		if len(m) == 0 {
			t.Errorf("%s: no check", f)
		}
		for _, x := range m {
			if !regexp.MustCompile("(?m)" + x[1]).MatchString(pa) {
				t.Errorf("%s: %s is not in the start file", f, x[1])
			}
		}
	}
	if text, _, err := Content(files(mainConf, read("config/sfeq-policy.conf"))); err != nil {
		t.Errorf("with our policy file: %v", err)
	} else if alone, _, _ := Content(files(mainConf)); text != alone {
		t.Error("our policy file changes the rule")
	}
}

func TestARuleThatCannotBeWrittenLeavesNoOldOne(t *testing.T) {
	p := phone(t)
	if err := os.WriteFile(p.File, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	was := createTemp
	createTemp = func(string, string) (*os.File, error) { return nil, errors.New("no space") }
	defer func() { createTemp = was }()
	if err := p.Set(true); err == nil || there(p) {
		t.Errorf("%v, there %v", err, there(p))
	}
}

func TestMatch(t *testing.T) {
	props := map[string]string{"a.b": "true"}
	for _, c := range []struct {
		m    Match
		want bool
	}{
		{Match{"a.b", "equals", "true"}, true},
		{Match{"a.b", "equals", "tru"}, false},
		{Match{"a.b", "startswith", "tr"}, true},
		{Match{"a.c", "equals", "true"}, false},
		{Match{"", "equals", "sink.x"}, true},
		{Match{"", "startswith", "sink.y"}, false},
	} {
		if got := c.m.Fits("sink.x", props); got != c.want {
			t.Errorf("%+v: %v", c.m, got)
		}
	}
}

const system = `load-module module-keepalive
.nofail
.include /etc/pulse/default_sailfish.pa.d
.fail
.ifexists /etc/pulse/x.pa
.include /etc/pulse/x.pa
.endif
load-module module-policy-enforcement
`

const snippet = `# sfeq
.nofail
.ifexists /usr/lib64/ladspa/sfeq.so
load-module module-ladspa-sink sink_name=sink.sfeq sink_master=sink.a plugin=/p sink_properties='device.description=Equalizer sfeq.route=true'
.endif
load-module module-remap-sink sink_name=sink.sfeq_plain master=sink.a sink_properties='device.description=P sfeq.route=true'
load-module module-remap-sink sink_name=sink.sfeq_last sink_properties='device.description=P sfeq.route=true'
`

func TestOutputsAreLoadedBeforeThePolicy(t *testing.T) {
	if err := startFiles(system, snippet); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"our file is not read":          {strings.Replace(system, ".include /etc/pulse/default_sailfish.pa.d", "", 1), snippet},
		"only read under a condition":   {strings.Replace(system, ".include /etc/pulse/default_sailfish.pa.d", ".ifexists x\n.include /etc/pulse/default_sailfish.pa.d\n.endif", 1), snippet},
		"read after the policy":         {"load-module module-policy-enforcement\n" + system, snippet},
		"policy with files of its own":  {strings.Replace(system, "policy-enforcement", "policy-enforcement configdir=/x", 1), snippet},
		"no policy":                     {strings.Replace(system, "load-module module-policy-enforcement", "", 1), snippet},
		"an older version's file":       {system, "load-module module-ladspa-sink sink_name=sink.sfeq sink_properties=device.description=Equalizer\n"},
		"last output without the mark":  {system, strings.Replace(snippet, "sink.sfeq_last sink_properties='device.description=P sfeq.route=true'", "sink.sfeq_last", 1)},
		"last output only under a test": {system, strings.Replace(snippet, ".endif\n", "", 1) + ".endif\n"},
		"last output commented out":     {system, strings.Replace(snippet, "load-module module-remap-sink sink_name=sink.sfeq_last", "#load-module module-remap-sink sink_name=sink.sfeq_last", 1)},
		"last output needs another":     {system, strings.Replace(snippet, "sink.sfeq_last", "sink.sfeq_last master=sink.a", 1)},
		"a failure stops the start":     {strings.Replace(system, ".nofail", "", 1), strings.Replace(snippet, ".nofail", "", 1)},
	} {
		if startFiles(c[0], c[1]) == nil {
			t.Errorf("%s: not noticed", name)
		}
	}
}

// phone lays out the files of a phone in a folder.
func phone(t *testing.T) Paths {
	d := t.TempDir()
	p := Paths{
		Conf: filepath.Join(d, "xpolicy.conf"), ConfDir: filepath.Join(d, "xpolicy.conf.d"),
		System: filepath.Join(d, "system.pa"), Snippet: filepath.Join(d, "zz-sfeq.pa"),
		Modules: []string{filepath.Join(d, "lib*", "modules")}, File: filepath.Join(d, "var", "route.conf"),
	}
	for _, x := range []string{p.ConfDir, filepath.Join(d, "lib9", "modules"), filepath.Dir(p.File)} {
		if err := os.MkdirAll(x, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(f, s string) {
		if err := os.WriteFile(f, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(p.Conf, mainConf)
	write(p.System, system)
	write(p.Snippet, snippet)
	write(filepath.Join(d, "lib9", "modules", "module-remap-sink.so"), "")
	return p
}

func there(p Paths) bool { _, err := os.Lstat(p.File); return err == nil }

func TestSetAndCheck(t *testing.T) {
	p := phone(t)
	if err := p.Set(true); err != nil || !there(p) {
		t.Fatalf("on: %v", err)
	}
	b, _ := os.ReadFile(p.File)
	if want, _, err := p.Want(); err != nil || string(b) != want {
		t.Errorf("not what is wanted: %v", err)
	}
	was, _ := os.Stat(p.File)
	if err := p.Set(true); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.Stat(p.File); !os.SameFile(was, now) {
		t.Error("the same rule is written again: its time says since when it is there")
	}
	if err := p.Check(); err != nil || !there(p) {
		t.Errorf("nothing changed, but it is gone: %v", err)
	}
	if err := p.Set(false); err != nil || there(p) {
		t.Errorf("off: %v", err)
	}
	if err := p.Check(); err != nil || there(p) {
		t.Errorf("check never writes a rule: %v", err)
	}
	if e, _ := os.ReadDir(filepath.Dir(p.File)); len(e) != 0 {
		t.Errorf("something is left behind: %v", e)
	}
}

func TestCheckTakesAwayWhatDoesNotFitAnyMore(t *testing.T) {
	for name, change := range map[string]func(p Paths) error{
		"older version of the package": func(p Paths) error {
			return os.WriteFile(p.Snippet, []byte("load-module module-ladspa-sink sink_name=sink.sfeq\n"), 0644)
		},
		"our start file is gone": func(p Paths) error { return os.Remove(p.Snippet) },
		"other start file":       func(p Paths) error { return os.WriteFile(p.System, []byte("x\n"), 0644) },
		"no remap module":        func(p Paths) error { return os.RemoveAll(filepath.Join(filepath.Dir(p.Conf), "lib9")) },
		"other speaker rule": func(p Paths) error {
			return os.WriteFile(p.Conf, []byte(strings.Replace(mainConf, "$wait", "300", 1)), 0644)
		},
		"a new policy file": func(p Paths) error {
			return os.WriteFile(filepath.Join(p.ConfDir, "a.conf"), []byte("[variable]\nmedia = droid.output.other\n[device]\ntype=ihf\nsink=$media@equals:x\n"), 0644)
		},
		"half a file": func(p Paths) error { return os.WriteFile(p.File, []byte("[device]\ntype"), 0644) },
	} {
		p := phone(t)
		if err := p.Set(true); err != nil {
			t.Fatal(err)
		}
		if err := change(p); err != nil {
			t.Fatal(err)
		}
		_ = p.Check()
		if there(p) {
			t.Errorf("%s: the rule stays", name)
		}
	}
}

func TestOwnRuleAndOverridesAreReadLikeThePolicyDoes(t *testing.T) {
	p := phone(t)
	put := func(name, s string) {
		if err := os.WriteFile(filepath.Join(p.ConfDir, name), []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, _, err := p.Want()
	if err != nil {
		t.Fatal(err)
	}
	put(Name, want) // our own is not one of the phone's
	put("note.txt", "[broken")
	put("b.conf", "[broken")
	put("b.conf.override", "[variable]\nx = y\n")
	if got, _, err := p.Want(); err != nil || got != want {
		t.Errorf("%v\n%s", err, got)
	}
	put("c.conf", "[broken")
	if _, _, err := p.Want(); err == nil {
		t.Error("a file that cannot be read stops the sound service: not ours to add to")
	}
}
