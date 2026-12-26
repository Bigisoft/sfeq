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

// leaveGoneEqs moves the players off such equalizers and returns the other
// streams; routeMu is held.
func leaveGoneEqs(sk []sinkInfo, ins []input, to string) []input {
	ids := playersOn(goneBtEqs(sk, ins), ins)
	if len(ids) == 0 {
		return ins
	}
	if to == "" {
		if to = phoneOutput(); to == "" {
			return ins
		}
	}
	for _, id := range ids {
		log.Printf("the Bluetooth output is gone: moving stream %s to %s", id, to)
		if _, err := pactl("move-sink-input", id, to); err != nil {
			log.Printf("move %s to %s: %v", id, to, err)
		}
	}
	return slices.DeleteFunc(slices.Clone(ins), func(in input) bool { return slices.Contains(ids, in.id) })
}

// ---------- a connected device without an output ----------

// cardOut says whether the sound service can play to a device that has a
// music channel.
type cardOut int

const (
	cardFine      cardOut = iota
	cardNone              // it has no output for it
	cardElsewhere         // it plays elsewhere, and turned this one off for that
)

func cardOutput(card string, cards []cardInfo, sinksOut, master string) cardOut {
	i := slices.IndexFunc(cards, func(c cardInfo) bool { return c.name == card })
	switch {
	case i >= 0 && cards[i].active != "off":
		return cardFine
	case strings.Contains(sinksOut, "Name: bluez_sink."), phoneKey(sinksOut, master) == outWired:
		return cardElsewhere
	}
	return cardNone
}

func cardOf(addr string) string { return "bluez_card." + strings.ReplaceAll(addr, ":", "_") }

// markNoOutput marks the devices that have a music channel the sound
// service cannot use. A call turns the music off too: that is no fault.
func markNoOutput(links []btLink) {
	mu.Lock()
	playing := len(outs.bt) > 0
	mu.Unlock()
	if playing || !slices.ContainsFunc(links, func(l btLink) bool { return l.connected && l.music }) {
		return
	}
	cardsOut, err := pactl("list", "cards")
	if err != nil {
		return
	}
	sinksOut, err := pactl("list", "sinks")
	if err != nil || maybeCall() {
		return
	}
	cards := parseCards(cardsOut)
	for i, l := range links {
		links[i].noOut = l.music && cardOutput(cardOf(l.addr), cards, sinksOut, master()) == cardNone
	}
}
