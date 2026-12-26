// Package eqroute writes the audio policy rule that lets the sound service
// itself start music on the equalizer.
//
// A stream that is moved to the equalizer after it started keeps the smaller
// buffer it got while it had no output, for as long as it plays. One that
// starts there gets the buffer it asked for, without a hole after the start.
// The policy decides where music starts, by a [device] rule per route (the
// speaker, a wired headset, ...), and a later file replaces a rule.
//
// Nothing about the phone is known here: the rules are the phone's own ones,
// with only the output changed, for every route that plays on the same output
// as the speaker. Routes of calls and Bluetooth stay as they are. When
// anything is not understood there is no rule, and the equalizer service
// moves the music as before.
//
// The policy module reads its files once, when the sound service starts. A
// rule whose output does not exist leaves music without one and ends the
// sound service at the next change of the route, and a file it cannot read
// keeps the sound service from starting. So:
//   - The outputs carry a property (Property) of ours: the equalizer, and
//     after it two plain ones that load without the plugin and without a
//     known output. They are loaded in the same start, before the policy
//     (config/zz-sfeq.pa); that is checked before a rule is written.
//   - The package owns only a link in the policy's folder, to File. Another
//     version of the package, or none, has no link and so no rule. A link
//     that leads nowhere is skipped by the policy.
//   - The equalizer's own stream must be left alone by the policy, or it would
//     be moved into the equalizer itself. The rule says so again, and there is
//     none when a rule of the phone could come first.
//   - File only ever appears complete, and is what Content says now or is
//     taken away: at every start of the phone and when something it depends
//     on changes (config/sfeq-route-check.*).
//
// File belongs to root. The root helper writes it when the equalizer service
// asks (internal/forget) and reads nothing from the request but on or off.
package eqroute

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	Property = "sfeq.route" // "true" on the outputs music may start on
	Group    = "sfeqroute"  // policy group of the plain outputs' own streams: shows that the rule is in use

	MainSink  = "sink.sfeq"
	PlainSink = "sink.sfeq_plain"
	LastSink  = "sink.sfeq_last"

	Name = "zz-sfeq-route.conf" // of the link in the policy's folder

	// the names of the requests in forget.RequestDir
	On  = "route-on"
	Off = "route-off"

	ownStream   = "sfeq-equalizer"  // media.name of the equalizer's own stream
	remapStream = "Remapped Stream" // and of module-remap-sink's
	ownRole     = "filter"          // media.role of both

	internalGroup = "internal" // the policy's group that is left alone
)

// Paths are the files it goes by.
type Paths struct {
	Conf, ConfDir   string   // the policy's
	System, Snippet string   // the sound service's start file and ours, which it includes
	Modules         []string // patterns of the folders with its modules
	File            string
}

var Phone = Paths{
	Conf:    "/etc/pulse/xpolicy.conf",
	ConfDir: "/etc/pulse/xpolicy.conf.d",
	System:  "/etc/pulse/default_sailfish.pa",
	Snippet: snippetDir + "/zz-sfeq.pa",
	Modules: []string{"/usr/lib64/pulse*/modules", "/usr/lib/pulse*/modules"},
	File:    "/var/lib/sfeq/route.conf",
}

const snippetDir = "/etc/pulse/default_sailfish.pa.d"

// Match is how a rule finds its output: by its name (Prop "") or a property.
type Match struct{ Prop, Method, Arg string }

func (m Match) Fits(name string, props map[string]string) bool {
	v, ok := name, true
	if m.Prop != "" {
		v, ok = props[m.Prop]
	}
	return ok && (m.Method == "equals" && v == m.Arg || m.Method == "startswith" && strings.HasPrefix(v, m.Arg))
}

// ---------- the policy's files ----------

// maxLine: the policy module reads lines in pieces of this size.
const maxLine = 511

// clean does what the policy module does with a line: without blanks and
// comments, except in quotes.
func clean(l string) (string, error) {
	if len(l) >= maxLine {
		return "", errors.New("a line that is too long")
	}
	var b strings.Builder
	quote := false
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !quote && (c == ' ' || c == '\t') {
			continue
		}
		if !quote && c == '#' {
			break
		}
		if c == '"' {
			quote = !quote
			continue
		}
		if c < 0x20 {
			return "", errors.New("a control character")
		}
		b.WriteByte(c)
	}
	if quote {
		return "", errors.New("an open quote")
	}
	return b.String(), nil
}

type line struct{ key, value, raw string }

type section struct {
	kind  string
	lines []line
}

func (s section) get(key string) string {
	v := ""
	for _, l := range s.lines {
		if l.key == key {
			v = l.value
		}
	}
	return v
}

func (s section) has(key string) bool {
	return slices.ContainsFunc(s.lines, func(l line) bool { return l.key == key })
}

var kinds = []string{"[variable]", "[group]", "[device]", "[card]", "[stream]", "[context-rule]", "[activity]"}

func parse(texts []string) ([]section, error) {
	var res []section
	for _, t := range texts {
		for _, raw := range strings.Split(t, "\n") {
			l, err := clean(raw)
			if err != nil {
				return nil, err
			}
			if l == "" {
				continue
			}
			if l[0] == '[' {
				if !slices.Contains(kinds, l) {
					return nil, errors.New("an unknown section")
				}
				res = append(res, section{kind: l})
				continue
			}
			k, v, ok := strings.Cut(l, "=")
			if !ok || len(res) == 0 {
				return nil, errors.New("a line that is no setting")
			}
			s := &res[len(res)-1]
			s.lines = append(s.lines, line{k, v, strings.TrimSpace(raw)})
		}
	}
	return res, nil
}

// variables: a value that is the name of one stands for it, also in a chain;
// the last definition in all files counts everywhere.
type variables map[string]string

func (vs variables) value(s string) (string, error) {
	for range len(vs) + 1 {
		v, ok := vs[s]
		if !ok {
			if strings.HasPrefix(s, "$") {
				return "", errors.New("an unknown variable")
			}
			return s, nil
		}
		s = v
	}
	return "", errors.New("a variable that stands for itself")
}

func (vs variables) match(def string) (Match, error) {
	how, arg, ok := strings.Cut(def, ":")
	if !ok {
		return Match{}, errors.New("an output that is not described")
	}
	prop, method, byProp := strings.Cut(how, "@")
	if !byProp {
		prop, method = "", how
	}
	p, err := vs.value(prop)
	if err != nil {
		return Match{}, err
	}
	a, err := vs.value(arg)
	if err != nil {
		return Match{}, err
	}
	return Match{p, method, a}, nil
}

// the settings of a [device] rule that can be taken over as they are
var deviceKeys = []string{"type", "sink", "ports", "flags", "delay"}

func isCall(route string) bool {
	return strings.HasSuffix(route, "forcall") || strings.HasSuffix(route, "foralien")
}

var streamKeys = []string{"name", "property", "client", "sink", "user", "exe", "group", "flags", "port_if_active", "set-properties"}

// ownStreams: no rule of the phone comes before ours for the own streams of our
// outputs. The first [stream] rule that fits a stream counts, and one that has
// its name already is changed instead of a new one added, whatever program it is
// for: so one with a name of ours could change our rule, if its file comes
// later. These streams belong to no program, so other rules for one do not fit.
func (vs variables) ownStreams(secs []section) error {
	other := errors.New("a rule of the phone may take our own streams")
	for _, s := range secs {
		if s.kind != "[stream]" {
			continue
		}
		for _, l := range s.lines {
			if !slices.Contains(streamKeys, l.key) {
				return errors.New("a rule for streams with an unknown setting")
			}
		}
		ofProgram := s.has("exe") || s.has("client") || s.has("user")
		var m Match
		var err error
		switch {
		case s.has("name") && s.has("property"):
			return other // the later one counts: not worth telling
		case s.has("name"):
			m.Prop, m.Method = "media.name", "equals"
			m.Arg, err = vs.value(s.get("name"))
		case s.has("property"):
			m, err = vs.match(s.get("property"))
		case ofProgram:
			continue
		default:
			return other
		}
		if err != nil {
			return err
		}
		byName := m == Match{"media.name", "equals", ownStream} || m == Match{"media.name", "equals", remapStream}
		group, err := vs.value(s.get("group"))
		if err != nil {
			return err
		}
		if byName && group == internalGroup && !s.has("sink") {
			continue
		}
		if byName {
			return other
		}
		if ofProgram {
			continue
		}
		if m.Prop != "media.name" && m.Prop != "media.role" {
			continue
		}
		if m.Method != "equals" && m.Method != "startswith" {
			return other
		}
		for _, name := range []string{ownStream, remapStream} {
			if m.Fits("", map[string]string{"media.name": name, "media.role": ownRole}) {
				return other
			}
		}
	}
	return nil
}

// Content is the rule for a phone with these policy files (in the order they
// are read) and how the phone finds the output of its speaker.
func Content(texts []string) (string, Match, error) {
	secs, err := parse(texts)
	if err != nil {
		return "", Match{}, err
	}
	vars := variables{}
	for _, s := range secs {
		if s.kind == "[variable]" {
			for _, l := range s.lines {
				vars["$"+l.key] = l.value
			}
		}
	}
	// the last rule for a route counts; those for microphones are separate
	rules := map[string]section{}
	var routes []string
	var internal section
	for _, s := range secs {
		switch {
		case s.kind == "[group]" && s.get("name") == internalGroup:
			internal = s
		case s.kind == "[device]" && s.has("sink") && !s.has("source"):
			route, err := vars.value(s.get("type"))
			if err != nil {
				return "", Match{}, err
			}
			if _, ok := rules[route]; !ok {
				routes = append(routes, route)
			}
			rules[route] = s
		}
	}
	if internal.get("flags") != "nopolicy" {
		return "", Match{}, errors.New("no group that is left alone")
	}
	if err := vars.ownStreams(secs); err != nil {
		return "", Match{}, err
	}
	speaker, ok := rules["ihf"]
	if !ok {
		return "", Match{}, errors.New("no rule for the speaker")
	}
	out, err := vars.match(speaker.get("sink"))
	if err != nil {
		return "", Match{}, err
	}
	if out.Method != "equals" && out.Method != "startswith" || out.Arg == "" || strings.HasPrefix(out.Arg, "bluez") {
		return "", Match{}, errors.New("the speaker's output is found in another way")
	}
	var b strings.Builder
	b.WriteString("# sfeq: music for the speaker and wired headphones starts on the equalizer.\n" +
		"# This phone's own rules with only the output changed. Written by the\n" +
		"# Equalizer, which takes it away when it does not fit any more.\n\n")
	for _, route := range routes {
		s := rules[route]
		if isCall(route) {
			continue
		}
		if m, err := vars.match(s.get("sink")); err != nil || m != out {
			continue
		}
		fmt.Fprintf(&b, "[device]\ntype = %s\nsink = %s@equals:\"true\"\n", route, Property)
		for _, l := range s.lines {
			if !slices.Contains(deviceKeys, l.key) {
				return "", Match{}, errors.New("a rule with an unknown setting")
			}
			if l.key != "type" && l.key != "sink" {
				b.WriteString(l.raw + "\n")
			}
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "[group]\nname = %s\n", Group)
	for _, l := range internal.lines {
		if l.key != "name" {
			b.WriteString(l.raw + "\n")
		}
	}
	fmt.Fprintf(&b, "\n[stream]\nproperty = media.name@equals:%q\ngroup = %s\n", ownStream, internalGroup)
	fmt.Fprintf(&b, "\n[stream]\nproperty = media.name@equals:%q\ngroup = %s\n", remapStream, Group)
	return b.String(), out, nil
}

// texts reads the policy's files in its order. X.override takes the place of X.
func (p Paths) texts() ([]string, error) {
	files := []string{p.Conf}
	if _, err := os.Stat(p.Conf + ".override"); err == nil {
		files[0] += ".override"
	}
	ents, err := os.ReadDir(p.ConfDir) // sorted
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, e := range ents {
		names[e.Name()] = true
	}
	for _, e := range ents {
		n := e.Name()
		if n == Name || !strings.HasSuffix(n, ".conf") && !strings.HasSuffix(n, ".conf.override") || names[n+".override"] {
			continue
		}
		files = append(files, filepath.Join(p.ConfDir, n))
	}
	var res []string
	for i, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) && i > 0 {
			continue // a link that leads nowhere
		}
		if err != nil {
			return nil, err
		}
		res = append(res, string(b))
	}
	return res, nil
}

// ---------- the sound service's start files ----------

// startLines returns the commands that always run, with whether a failure
// there is ignored.
func startLines(text string, nofail bool) (cmds []string, ignored []bool, after bool) {
	depth := 0
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		switch w, _, _ := strings.Cut(l, " "); {
		case l == "" || l[0] == '#':
		case w == ".fail" || w == ".nofail":
			nofail = w == ".nofail"
		case w == ".ifexists":
			depth++
		case w == ".endif":
			depth--
		case w == ".else" || depth > 0:
		default:
			cmds, ignored = append(cmds, l), append(ignored, nofail)
		}
	}
	return cmds, ignored, nofail
}

// startFiles: the sound service loads our outputs, with the property, before
// the policy, and the last of them needs neither the plugin nor an output
// that this phone may not have.
func startFiles(system, snippet string) error {
	cmds, ignored, _ := startLines(system, false)
	ours, nofail := -1, false
	for i, c := range cmds {
		f := strings.Fields(c)
		if f[0] == ".include" && len(f) == 2 && strings.TrimSuffix(f[1], "/") == snippetDir {
			ours, nofail = i, ignored[i]
		}
		if f[0] == "load-module" && len(f) > 1 && f[1] == "module-policy-enforcement" {
			if len(f) > 2 {
				return errors.New("the policy has files of its own")
			}
			if ours < 0 {
				break
			}
			return ownOutputs(snippet, nofail)
		}
	}
	return errors.New("the sound service starts in another way")
}

func ownOutputs(snippet string, nofail bool) error {
	cmds, ignored, _ := startLines(snippet, nofail)
	for i, c := range cmds {
		if strings.HasPrefix(c, "load-module module-remap-sink ") && strings.Contains(c, " sink_name="+LastSink+" ") &&
			strings.Contains(c, Property+"=true") && !strings.Contains(c, " master=") && ignored[i] {
			return nil
		}
	}
	return errors.New("our outputs are not loaded at the start")
}

// Want is the rule for this phone as it is now.
func (p Paths) Want() (string, Match, error) {
	sys, err := os.ReadFile(p.System)
	if err != nil {
		return "", Match{}, err
	}
	own, err := os.ReadFile(p.Snippet)
	if err != nil {
		return "", Match{}, err
	}
	if err := startFiles(string(sys), string(own)); err != nil {
		return "", Match{}, err
	}
	module := false
	for _, d := range p.Modules {
		m, _ := filepath.Glob(filepath.Join(d, "module-remap-sink.so"))
		module = module || len(m) > 0
	}
	if !module {
		return "", Match{}, errors.New("the sound service has no module for plain outputs")
	}
	texts, err := p.texts()
	if err != nil {
		return "", Match{}, err
	}
	return Content(texts)
}

// ---------- the file ----------

func (p Paths) remove() error {
	if err := os.Remove(p.File); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

var createTemp = os.CreateTemp // replaced in a test

// Set writes or removes the rule. It is taken away too when there is none for
// this phone or the new one cannot be written.
func (p Paths) Set(on bool) error {
	if !on {
		return p.remove()
	}
	want, _, err := p.Want()
	if err != nil {
		return errors.Join(err, p.remove())
	}
	if have, err := os.ReadFile(p.File); err == nil && string(have) == want {
		return nil // its time says since when it is there
	}
	if err := p.write(want); err != nil {
		return errors.Join(err, p.remove())
	}
	return nil
}

func (p Paths) write(want string) error {
	tmp, err := createTemp(filepath.Dir(p.File), ".route-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(want)
	if err == nil {
		err = tmp.Chmod(0644)
	}
	if err == nil {
		err = tmp.Sync() // never half a file, also when the phone goes off now
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p.File)
}

// Check takes the rule away when it is not the one for this phone any more.
// It never writes one: whether it is right is for the equalizer service to
// say, which sees the outputs.
func (p Paths) Check() error {
	have, err := os.ReadFile(p.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		var want string
		if want, _, err = p.Want(); err == nil && string(have) == want {
			return nil
		}
	}
	return errors.Join(err, p.remove())
}

// Outputs is how the policy finds the output of a route: by the phone's rules
// for it and by ours, when it is there. Nothing: not known, or a rule that
// finds its output in a way that is not understood here.
func (p Paths) Outputs(route string) []Match {
	texts, err := p.texts()
	if err != nil {
		return nil
	}
	if b, err := os.ReadFile(p.File); err == nil {
		texts = append(texts, string(b))
	}
	secs, err := parse(texts)
	if err != nil {
		return nil
	}
	vars := variables{}
	for _, s := range secs {
		if s.kind == "[variable]" {
			for _, l := range s.lines {
				vars["$"+l.key] = l.value
			}
		}
	}
	var res []Match
	for _, s := range secs {
		if s.kind != "[device]" || !s.has("sink") || s.has("source") {
			continue
		}
		if r, err := vars.value(s.get("type")); err != nil || r != route {
			continue
		}
		m, err := vars.match(s.get("sink"))
		if err != nil || m.Method != "equals" && m.Method != "startswith" {
			return nil
		}
		res = append(res, m)
	}
	return res
}
