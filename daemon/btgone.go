package main

// Bluetooth equalizers whose device has no output any more.
//
// An equalizer on a Bluetooth device normally ends with the device's output.
// It stays when a switch lost that output: its own stream was parked then
// (btpark.go) and moved to the phone's output. Music sent to it would play on
// the phone's speaker with the sound of the headphones and without the
// speaker's protection, and the headphones would look like the output in
// use. So such an equalizer does not count as an output, and the players
// leave it. When the device's output is back it is used again (strayBtEqs).

import (
	"log"
	"slices"
	"strings"
)

// goneBtEqs finds them, by the index of their sink. While a switch runs the
// equalizer's stream is on the stand-in: that one is not gone.
func goneBtEqs(sk []sinkInfo, ins []input) map[string]bool {
	name := map[string]string{}
	for _, s := range sk {
		name[s.idx] = s.name
	}
	res := map[string]bool{}
	for _, s := range sk {
		if !btEqAlone(sk, s) {
			continue
		}
		gone := true
		for _, in := range ins {
			if in.module == s.module && isEqStream(in) {
				on, known := name[in.sink]
				// not known: an output newer than this list
				gone = known && on != standinSink
			}
		}
		if gone {
			res[s.idx] = true
		}
	}
	return res
}

// btEqAlone: an equalizer for a Bluetooth device that has no output.
func btEqAlone(sk []sinkInfo, s sinkInfo) bool {
	if !strings.HasPrefix(s.name, btPrefix) || s.module == "" {
		return false
	}
	_, ok := btSinkOf(sk, "bluez_card."+strings.TrimPrefix(btEqBase(s.name), btPrefix))
	return !ok
}

// strayBtEqs: Bluetooth equalizers whose own stream is not on the
// headphones they are for although those are connected (a switch that lost
// them left it on the phone's output): stream -> the sink it belongs on.
func strayBtEqs(sk []sinkInfo, ins []input) map[string]string {
	res := map[string]string{}
	for _, s := range sk {
		if !strings.HasPrefix(s.name, btPrefix) || s.module == "" {
			continue
		}
		bt, ok := btSinkOf(sk, "bluez_card."+strings.TrimPrefix(btEqBase(s.name), btPrefix))
		if !ok {
			continue
		}
		for _, in := range ins {
			if in.module == s.module && isEqStream(in) && in.sink != bt.idx {
				res[in.id] = bt.name
			}
		}
	}
	return res
}

func withoutSinks(sk []sinkInfo, gone map[string]bool) []sinkInfo {
	return slices.DeleteFunc(slices.Clone(sk), func(s sinkInfo) bool { return gone[s.idx] })
}

// playersOn: the streams on these sinks, without the equalizers' own.
func playersOn(on map[string]bool, ins []input) []string {
	var ids []string
	for _, in := range ins {
		if on[in.sink] && !isEqStream(in) {
			ids = append(ids, in.id)
		}
	}
	return ids
}

// leaveGoneEqs moves the players off such equalizers and returns the streams
// as they are then; routeMu is held.
func leaveGoneEqs(sk []sinkInfo, ins []input, to string, move func(id, to string) error) []input {
	gone := goneBtEqs(sk, ins)
	ids := playersOn(gone, ins)
	if len(ids) == 0 {
		return ins
	}
	if to == "" {
		if to = phoneOutput(); to == "" {
			return ins
		}
	}
	dst, _ := findSink(sk, to)
	name := map[string]string{}
	for _, s := range sk {
		name[s.idx] = s.name
	}
	res := slices.Clone(ins)
	for i, in := range res {
		if !slices.Contains(ids, in.id) {
			continue
		}
		log.Printf("the Bluetooth output is gone: moving stream %s to %s", in.id, to)
		if err := move(in.id, to); err != nil {
			log.Printf("move %s to %s: %v", in.id, to, err)
			continue
		}
		displaced[in.id] = strings.TrimPrefix(btEqBase(name[in.sink]), btPrefix)
		tracker.moved(in.id, name[in.sink], to)
		res[i].sink = dst.idx
	}
	return res
}

func moveStream(id, to string) error {
	_, err := pactl("move-sink-input", id, to)
	return err
}

// ---------- the way back ----------

// displaced: the players that were moved to the phone because their
// Bluetooth output was gone, and the device as in its sink's name ("": not
// known). The policy still sends media to that device, so it moves nothing
// when the output comes back; guarded by routeMu.
var displaced = map[string]string{}

// displacedBack says which of them go back to which output, and which to
// forget: they ended, or somebody moved them since.
func displacedBack(sk []sinkInfo, ins []input, from map[string]string, phone string) (back map[string]string, forget []string) {
	back = map[string]string{}
	name := map[string]string{}
	for _, s := range sk {
		name[s.idx] = s.name
	}
	for id, dev := range from {
		i := slices.IndexFunc(ins, func(in input) bool { return in.id == id })
		if i < 0 {
			forget = append(forget, id)
			continue
		}
		if on := name[ins[i].sink]; on != phone && !isMainEq(on) {
			forget = append(forget, id)
			continue
		}
		if b := slices.IndexFunc(sk, func(s sinkInfo) bool {
			return strings.HasPrefix(s.name, "bluez_sink."+dev) && (dev == "" || strings.HasPrefix(s.name, "bluez_sink."+dev+"."))
		}); b >= 0 {
			back[id] = sk[b].name
		}
	}
	return back, forget
}

// returnDisplaced moves them back, as long as the policy sends media to
// Bluetooth. Routing then gives them the equalizer there; routeMu is held.
func returnDisplaced() {
	if len(displaced) == 0 {
		return
	}
	out, err := looks.list("sinks")
	if err != nil {
		return
	}
	insOut, err := looks.list("sink-inputs")
	if err != nil {
		return
	}
	back, forget := displacedBack(parseSinks(out), parseInputs(insOut), displaced, phoneOutput())
	for _, id := range forget {
		delete(displaced, id)
	}
	if len(back) == 0 {
		return
	}
	if mods, err := looks.list("modules"); err != nil || !strings.HasPrefix(routeTarget(mods), "bta2dp") {
		return
	}
	for id, to := range back {
		log.Printf("the Bluetooth output is back: moving stream %s to %s", id, to)
		if err := moveStream(id, to); err != nil {
			log.Printf("move %s to %s: %v", id, to, err)
		}
		delete(displaced, id) // once
	}
}

// ---------- a connected device without an output ----------

// cardOut says whether the sound service can play to a device that has a
// music channel.
type cardOut int

const (
	cardFine      cardOut = iota
	cardNone              // it has no output for it
	cardElsewhere         // it plays elsewhere, and turned this one off for that
	cardCall              // the same for a call
)

// cardOutput goes by where the policy sends media (target): it turns a
// Bluetooth card off for calls, wired headphones and the like. With "ihf"
// (the speaker) and a connected device there is no reason to.
func cardOutput(card string, cards []cardInfo, sk []sinkInfo, target string) cardOut {
	i := slices.IndexFunc(cards, func(c cardInfo) bool { return c.name == card })
	switch {
	case i >= 0 && (cards[i].active == "handsfree_head_unit" || cards[i].active == "headset_head_unit"),
		callRoute(target):
		return cardCall
	}
	if _, ok := btSinkOf(sk, card); ok {
		return cardFine
	}
	if slices.ContainsFunc(sk, func(s sinkInfo) bool { return strings.HasPrefix(s.name, "bluez_sink.") }) {
		return cardElsewhere
	}
	if target == "" || target == "ihf" || strings.HasPrefix(target, "bta2dp") {
		return cardNone
	}
	return cardElsewhere
}

func cardOf(addr string) string { return "bluez_card." + strings.ReplaceAll(addr, ":", "_") }

// markNoOutput marks the devices that have a music channel the sound
// service cannot use. False: it did not answer, so nothing is known.
func markNoOutput(links []btLink) bool {
	mu.Lock()
	playing := len(outs.bt) > 0
	mu.Unlock()
	if playing || !slices.ContainsFunc(links, func(l btLink) bool { return l.connected && l.music }) {
		return true
	}
	var out [3]string
	for i, what := range []string{"cards", "sinks", "modules"} {
		var err error
		if out[i], err = looks.list(what); err != nil {
			return false
		}
	}
	cards, sk, target := parseCards(out[0]), parseSinks(out[1]), routeTarget(out[2])
	for i, l := range links {
		links[i].noOut = l.music && cardOutput(cardOf(l.addr), cards, sk, target) == cardNone
	}
	return true
}
