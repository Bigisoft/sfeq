package main

// Microphone in app calls. zz-sfeq-voip.conf keeps Bluetooth headphones in
// music mode (A2DP) during App Support calls and records with the phone's
// own microphone, so music stays at full quality. With the setting
// "Headphones" (appCallMic "headset") the service switches the headphones
// to their call profile while an app call runs instead (HFP, else HSP), moves
// the call's microphone stream to the headphones' microphone, and switches
// them back to music mode when the call ends or the setting goes back to
// "Phone". Done here and not with a second policy file: the policy reads
// its files only when the sound service starts, so a choice made in the
// app could not take effect before a restart, and the stock definitions
// stay untouched. Phone calls over the mobile network never create an app
// call stream, so they are not affected. While the headphones are in their
// call profile, the HD voice handling (hdvoice.go) treats it as a
// Bluetooth call; back in music mode, the music quality logic (btcodec.go)
// takes over after its settle time, and both profile switches keep the
// music parked like a quality switch (btpark.go).
//
// If the audio policy keeps switching the headphones back to music mode,
// the service tries twice more and then leaves them alone for the call.

import (
	"log"
	"regexp"
	"strings"
)

type cardInfo struct {
	name, active string
	profiles     []string
}

var (
	reCardHead    = regexp.MustCompile(`^Card #\d+`)
	reCardProfile = regexp.MustCompile(`^\t\t([A-Za-z0-9_.-]+): `)
)

// parseCards reads `pactl list cards` (C locale).
func parseCards(out string) []cardInfo {
	var res []cardInfo
	section := ""
	for _, l := range strings.Split(out, "\n") {
		if reCardHead.MatchString(l) {
			res = append(res, cardInfo{})
			section = ""
			continue
		}
		if len(res) == 0 {
			continue
		}
		c := &res[len(res)-1]
		if strings.HasPrefix(l, "\t") && !strings.HasPrefix(l, "\t\t") {
			t := strings.TrimSpace(l)
			section, _, _ = strings.Cut(t, ":")
			if n, ok := strings.CutPrefix(t, "Name: "); ok {
				c.name = n
			} else if p, ok := strings.CutPrefix(t, "Active Profile: "); ok {
				c.active = p
			}
			continue
		}
		if section == "Profiles" {
			if m := reCardProfile.FindStringSubmatch(l); m != nil && !strings.Contains(l, "available: no") {
				c.profiles = append(c.profiles, m[1])
			}
		}
	}
	return res
}

// pickCallProfile: the headphones' call profile, HFP (which can carry
// HD voice) before HSP; "" when there is none.
func pickCallProfile(profiles []string) string {
	for _, want := range []string{"handsfree_head_unit", "headset_head_unit"} {
		for _, p := range profiles {
			if p == want {
				return p
			}
		}
	}
	return ""
}

type micOps struct {
	pactl      func(args ...string) (string, error)
	switchCard func(card string, change func() error) error
}

// appMic is the state of one app call; guarded by appMicMu.
type appMic struct {
	card, profile string          // the card switched to its call profile, and that profile
	tries         int             // switches to the call profile in this call
	gaveUp        bool            // the policy kept switching it back
	moved         map[string]bool // microphone streams moved to the headphones
}

const appMicTries = 3

func (m *appMic) setProfile(o micOps, card, profile string) bool {
	err := o.switchCard(card, func() error {
		_, err := o.pactl("set-card-profile", card, profile)
		return err
	})
	if err != nil {
		log.Printf("app call microphone: %s to %s: %v", card, profile, err)
		return false
	}
	return true
}

// step runs after every stream or card change: headset is the setting,
// call whether an app call runs.
func (m *appMic) step(o micOps, headset, call bool) {
	if !headset || !call {
		if m.card != "" && !m.gaveUp {
			if c, ok := findCard(o, m.card); ok && c.active == m.profile {
				if m.setProfile(o, m.card, "a2dp_sink") {
					log.Printf("app call microphone: %s back to music mode", m.card)
				}
			}
		}
		*m = appMic{}
		return
	}
	if m.gaveUp {
		return
	}
	if m.card == "" {
		out, err := o.pactl("list", "cards")
		if err != nil {
			return
		}
		for _, c := range parseCards(out) {
			if !strings.HasPrefix(c.name, "bluez_card.") || c.active != "a2dp_sink" {
				continue
			}
			p := pickCallProfile(c.profiles)
			if p == "" {
				continue
			}
			m.card, m.profile = c.name, p
			break
		}
		if m.card == "" {
			return
		}
	}
	c, ok := findCard(o, m.card)
	if !ok {
		*m = appMic{}
		return
	}
	if c.active != m.profile {
		if c.active != "a2dp_sink" {
			return // off or another profile: not ours to change
		}
		if m.tries >= appMicTries {
			m.gaveUp = true
			log.Printf("app call microphone: the audio policy keeps %s in music mode, leaving it there for this call", m.card)
			return
		}
		m.tries++
		if !m.setProfile(o, m.card, m.profile) {
			return
		}
		log.Printf("app call microphone: %s to %s", m.card, m.profile)
	}
	m.moveMic(o)
}

// moveMic moves the app call's microphone streams to the headphones'
// microphone (the policy may already have done it).
func (m *appMic) moveMic(o micOps) {
	dev := strings.TrimPrefix(m.card, "bluez_card.")
	out, err := o.pactl("list", "short", "sources")
	if err != nil {
		return
	}
	src, idx := "", ""
	for _, k := range parseShortSinks(out) {
		if strings.HasPrefix(k.name, "bluez_source."+dev+".") {
			src, idx = k.name, k.idx
		}
	}
	if src == "" {
		return
	}
	outs, err := o.pactl("list", "source-outputs")
	if err != nil {
		return
	}
	if m.moved == nil {
		m.moved = map[string]bool{}
	}
	for _, so := range parseSourceOutputs(outs) {
		if so.props["policy.group"] != "aliencall" || so.sink == idx || m.moved[so.id] {
			continue
		}
		if _, err := o.pactl("move-source-output", so.id, src); err != nil {
			log.Printf("app call microphone: move %s to %s: %v", so.id, src, err)
			continue
		}
		m.moved[so.id] = true
	}
}

var (
	reSourceOutput = regexp.MustCompile(`^Source Output #(\d+)`)
	reSourceOf     = regexp.MustCompile(`^\s+Source: (\d+)`)
)

// parseSourceOutputs reads `pactl list source-outputs`; the source index
// is kept in the sink field.
func parseSourceOutputs(out string) []input {
	var res []input
	for _, l := range strings.Split(out, "\n") {
		if m := reSourceOutput.FindStringSubmatch(l); m != nil {
			res = append(res, input{id: m[1], props: map[string]string{}})
			continue
		}
		if len(res) == 0 {
			continue
		}
		c := &res[len(res)-1]
		if m := reSourceOf.FindStringSubmatch(l); m != nil {
			c.sink = m[1]
		} else if m := reProp.FindStringSubmatch(l); m != nil {
			c.props[m[1]] = m[2]
		}
	}
	return res
}

func findCard(o micOps, name string) (cardInfo, bool) {
	out, err := o.pactl("list", "cards")
	if err != nil {
		return cardInfo{}, false
	}
	for _, c := range parseCards(out) {
		if c.name == name {
			return c, true
		}
	}
	return cardInfo{}, false
}

// ---------- live ----------

var (
	appMicMu  = make(chan struct{}, 1)
	appMicNow appMic
)

func appMicWanted() bool {
	mu.Lock()
	defer mu.Unlock()
	return cur.AppCallMic == "headset"
}

// checkAppMic runs after stream and card changes; never two at once.
func checkAppMic() {
	appMicMu <- struct{}{}
	defer func() { <-appMicMu }()
	if limited.Load() { // a switch of the profile moves streams, and nobody tells when the call ends
		appMicNow = appMic{}
		return
	}
	appMicNow.step(micOps{pactl: looks.pactl, switchCard: switchCard}, appMicWanted(), appCall.Load())
}
