package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const revSinks = `Sink #0
	Name: sink.primary_output
	Driver: module-droid-sink.c
	Owner Module: 1
	Properties:
		droid.output.media_latency = "false"
Sink #1
	Name: sink.deep_buffer
	Driver: module-droid-sink.c
	Owner Module: 1
	Properties:
		droid.output.media_latency = "true"
Sink #4
	Name: sink.sfeq
	Driver: module-ladspa-sink.c
	Owner Module: 3
	Properties:
		device.master_device = "sink.deep_buffer"
		device.ladspa.module = "/usr/lib64/ladspa/sfeq.so"
		device.ladspa.name = "Sailfish equalizer and enhancer"
Sink #9
	Name: sink.sfeq_r0a1b2c3d
	Driver: module-ladspa-sink.c
	Owner Module: 40
	Properties:
		device.master_device = "sink.deep_buffer"
		device.ladspa.name = "Sailfish equalizer and enhancer, revision 0a1b2c3d"
`

func setRev(t *testing.T, r string) {
	old := pluginRev
	pluginRev = r
	t.Cleanup(func() { pluginRev = old })
}

func TestSinksTellTheLoadedPluginRevision(t *testing.T) {
	setRev(t, "0a1b2c3d")
	m := mainEqs(parseSinks(revSinks))
	if len(m) != 2 || m[0].rev != "" || m[1].rev != "0a1b2c3d" {
		t.Fatalf("got %+v", m)
	}
	if isCurrent(m[0]) || !isCurrent(m[1]) {
		t.Error("only the second one runs the installed plugin")
	}
	pluginRev = "" // a build without a revision never calls a plugin outdated
	if !isCurrent(m[0]) {
		t.Error("without a revision nothing is outdated")
	}
}

func own(module, group string) input {
	return input{id: "e" + module, module: module, sink: "1",
		props: map[string]string{"media.name": "sfeq-equalizer", "policy.group": group}}
}

func TestChooseEq(t *testing.T) {
	setRev(t, "0a1b2c3d")
	both := mainEqs(parseSinks(revSinks))
	for _, c := range []struct {
		name      string
		cands     []sinkInfo
		ins       []input
		skip      map[string]bool
		want, bad string
	}{
		{"the installed plugin wins", both, []input{own("3", "internal"), own("40", "internal")}, nil, "sink.sfeq_r0a1b2c3d", ""},
		{"only the old one: keep using it", both[:1], []input{own("3", "internal")}, nil, "sink.sfeq", ""},
		{"the new one got the wrong group: the old one stays", both, []input{own("3", "internal"), own("40", "othermedia")}, nil, "sink.sfeq", ""},
		{"none is internal: compatibility mode", both, []input{own("3", "othermedia"), own("40", "othermedia")}, nil, "", "othermedia"},
		{"no group at all", both[:1], []input{own("3", "")}, nil, "", "none"},
		{"no stream seen: nothing known, no problem", both[:1], nil, nil, "sink.sfeq", ""},
		{"the new one stalled: the old one", both, []input{own("3", "internal"), own("40", "internal")}, map[string]bool{"sink.sfeq_r0a1b2c3d": true}, "sink.sfeq", ""},
		{"nothing there", nil, nil, nil, "", ""},
	} {
		got, bad := chooseEq(c.cands, c.ins, c.skip)
		if got != c.want || bad != c.bad {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, got, bad, c.want, c.bad)
		}
	}
}

func TestLiveName(t *testing.T) {
	setRev(t, "0a1b2c3d")
	sk := parseSinks(revSinks)
	if got := liveName(eqSink, nil); got != "sink.sfeq" {
		t.Errorf("free name: got %q", got)
	}
	if got := liveName(eqSink, sk[:3]); got != "sink.sfeq_r0a1b2c3d" {
		t.Errorf("old one loaded: got %q", got)
	}
	if got := liveName(eqSink, sk); got != "" {
		t.Errorf("both loaded, nothing more to load: got %q", got)
	}
	b := "sink.sfeq_bt_AA_BB_CC_DD_EE_FF"
	if got := btEqBase(b + "_r0a1b2c3d"); got != b {
		t.Errorf("got %q", got)
	}
	if got := btEqBase(b); got != b {
		t.Errorf("got %q", got)
	}
	for _, n := range []string{b, b + "_r0a1b2c3d", "sink.sfeq", "sink.sfeq_r0a1b2c3d"} {
		if !isEqSinkName(n) {
			t.Errorf("%s is an equalizer", n)
		}
	}
	if isEqSinkName(standinSink) {
		t.Error("the stand-in is no equalizer")
	}
}

const stockRules = `# comment
[group]
name = internal
[stream]
exe = foo
property = media.name@equals:"Foo"
group = internal
[stream]
property = media.name@startswith:"Simultaneous output on"
group    = internal
[stream]
property = x.role@equals:"loop"   # note
group = internal
[stream]
property = media.name@equals:"it's $odd"
group = internal
[stream]
property = media.role@equals:"x"
group = player
`

func TestInternalRules(t *testing.T) {
	ids := internalRules(stockRules)
	if len(ids) != 2 {
		t.Fatalf("want 2 usable rules, got %v", ids)
	}
	if got := ids[0].moduleArg(); got != `sink_input_properties='media.name="Simultaneous output on sfeq-equalizer" sfeq.equalizer="1"'` {
		t.Errorf("got %s", got)
	}
	if got := ids[1].moduleArg(); got != `sink_input_properties='x.role="loop" media.name="sfeq-equalizer" sfeq.equalizer="1"'` {
		t.Errorf("got %s", got)
	}
}

func TestFindIdentityAsksTheRunningSoundService(t *testing.T) {
	ids := append([]identity{ownIdentity}, internalRules(stockRules)...)
	groups := func(m map[string]string) func(identity) (string, error) {
		return func(id identity) (string, error) { return m[id.get("media.name")], nil }
	}
	// updated: the running service knows our rule
	id, ok, sure := findIdentity(ids, nil, groups(map[string]string{"sfeq-equalizer": "internal"}), func() bool { return false })
	if !ok || !sure || id.get("media.name") != "sfeq-equalizer" {
		t.Errorf("own rule: %v %v %v", id, ok, sure)
	}
	// fresh install: only the stock rule works
	id, ok, _ = findIdentity(ids, nil, groups(map[string]string{"sfeq-equalizer": "othermedia", "Simultaneous output on sfeq-equalizer": "internal"}), func() bool { return true })
	if !ok || id.get("media.name") != "Simultaneous output on sfeq-equalizer" {
		t.Errorf("stock rule: %v %v", id, ok)
	}
	// nothing works: never load
	if _, ok, sure = findIdentity(ids, nil, groups(nil), func() bool { return true }); ok || !sure {
		t.Errorf("no rule gives internal: ok=%v sure=%v", ok, sure)
	}
	// an equalizer that is internal proves its rule without a test stream
	asked := false
	probe := func(identity) (string, error) { asked = true; return "", nil }
	if _, ok, _ = findIdentity(ids, []input{own("3", "internal")}, probe, nil); !ok || asked {
		t.Errorf("loaded equalizer is proof enough: ok=%v asked=%v", ok, asked)
	}
	// cannot ask: fall back to the time the rule file was installed
	fail := func(identity) (string, error) { return "", errors.New("no pacat") }
	if _, ok, _ = findIdentity(ids, nil, fail, func() bool { return true }); !ok {
		t.Error("rule file older than the sound service: loaded")
	}
	if _, ok, sure = findIdentity(ids, nil, fail, func() bool { return false }); ok || sure {
		t.Errorf("could not ask: not ok and not final, got ok=%v sure=%v", ok, sure)
	}
}

func TestLoadArgsFor(t *testing.T) {
	base := strings.Fields("module-ladspa-sink sink_name=sink.sfeq sink_master=sink.deep_buffer plugin=/x/sfeq.so label=sfeq sink_properties=device.description=Equalizer sink_input_properties=media.name=sfeq-equalizer")
	got := loadArgsFor(base, "sink.sfeq_r1", "sink.main", "/x/sfeq-1.so", "", 0, ownIdentity)
	want := []string{"module-ladspa-sink", "sink_name=sink.sfeq_r1", "sink_master=sink.main", "plugin=/x/sfeq-1.so", "label=sfeq",
		"sink_properties=device.description=Equalizer", `sink_input_properties='media.name="sfeq-equalizer" sfeq.equalizer="1"'`}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if base[1] != "sink_name=sink.sfeq" {
		t.Error("the template must not change")
	}
}

func TestEqStreamWithAStockName(t *testing.T) {
	in := input{props: map[string]string{"media.name": "Simultaneous output on sfeq-equalizer", "sfeq.equalizer": "1"}}
	if !isEqStream(in) {
		t.Error("an equalizer stream under a stock rule's name is still ours")
	}
}

func TestMediaOutput(t *testing.T) {
	if got := mediaOutput(revSinks, "droid.output.media_latency"); got != "sink.deep_buffer" {
		t.Errorf("got %q", got)
	}
	if got := mediaOutput(revSinks, "nothing"); got != "" {
		t.Errorf("got %q", got)
	}
	if got := mediaProperty("[variable]\noutput_media_latency = my.prop\n"); got != "my.prop" {
		t.Errorf("got %q", got)
	}
}
