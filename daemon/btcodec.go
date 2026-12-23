package main

// Bluetooth music quality: Sailfish plays A2DP with plain SBC (bitpool 53,
// about 330 kbit/s). PulseAudio also offers SBC XQ (the same codec at a
// higher bitpool: 453 or 552 kbit/s), which nearly every SBC headset can
// decode, but never selects it.
//
// Switching the codec while the headphones are still setting up their
// connection breaks it (the A2DP profile disappears until they reconnect),
// so a card is only switched once it has been in A2DP mode for a few
// seconds, at most one switch at a time, and each level is tried only once
// per headset while the service runs (not again after every call or
// reconnect): a level that fails is remembered and the next lower one is
// tried at the next check. Changing the setting forgets the failures. Plain SBC is only switched to when the user
// chose Standard and the headphones play SBC XQ.

import (
	"log"
	"strings"
	"sync"
	"time"
)

// from best to plain
var btCodecs = []string{"sbc_xq_552", "sbc_xq_453", "sbc"}

const btSettle = 6 * time.Second

var btc struct {
	sync.Mutex
	seen  map[string]time.Time // card -> since when it is in A2DP mode
	tried map[string]bool      // card + "/" + codec, while the service runs
}

func btCodecWanted() string {
	mu.Lock()
	defer mu.Unlock()
	switch cur.BtCodec {
	case "sbc_xq_552", "sbc_xq_453":
		return cur.BtCodec
	}
	return "sbc"
}

// a2dpCards returns the Bluetooth cards that play music now (A2DP).
func a2dpCards() []string {
	out, err := pactl("list", "cards")
	if err != nil {
		return nil
	}
	var cards []string
	for _, blk := range strings.Split(out, "Card #") {
		if m := reCardBlock.FindStringSubmatch(blk); m != nil && m[2] == "a2dp_sink" {
			cards = append(cards, m[1])
		}
	}
	return cards
}

func cardCodec(card string) string {
	out, err := pactl("send-message", "/card/"+card+"/bluez", "get-codec")
	if err != nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(out), `"`)
}

func codecRank(c string) int {
	for i, x := range btCodecs {
		if x == c {
			return i
		}
	}
	return -1
}

// checkBtCodec runs on card events and when the user changes the setting.
func checkBtCodec() {
	btc.Lock()
	defer btc.Unlock()
	if btc.seen == nil {
		btc.seen, btc.tried = map[string]time.Time{}, map[string]bool{}
	}
	present := map[string]bool{}
	for _, card := range a2dpCards() {
		present[card] = true
		since, ok := btc.seen[card]
		if !ok {
			btc.seen[card] = time.Now()
			time.AfterFunc(btSettle+time.Second, checkBtCodec)
			continue
		}
		if time.Since(since) < btSettle {
			continue
		}
		have := cardCodec(card)
		if codecRank(have) < 0 {
			continue // unknown codec or not ready: leave it alone
		}
		want := btCodecWanted()
		target := ""
		if want == "sbc" {
			if have != "sbc" {
				target = "sbc"
			}
		} else {
			// the best untried level from the wanted one down, if better
			// than what plays now
			for _, c := range btCodecs[codecRank(want):] {
				if c == have || codecRank(c) > codecRank(have) {
					break
				}
				if !btc.tried[card+"/"+c] {
					target = c
					break
				}
			}
		}
		if target == "" || btc.tried[card+"/"+target] {
			continue
		}
		btc.tried[card+"/"+target] = true
		if _, err := pactl("send-message", "/card/"+card+"/bluez", "switch-codec", `"`+target+`"`); err != nil {
			log.Printf("bluetooth music: %s refused %s: %v", card, target, err)
			time.AfterFunc(btSettle, checkBtCodec) // next lower level
			continue
		}
		log.Printf("bluetooth music: %s switched to %s", card, target)
		// the switch recreates the card's sink; settle again before any
		// further step
		btc.seen[card] = time.Now()
	}
	// headphones that are gone or left music mode settle again when back
	for card := range btc.seen {
		if !present[card] {
			delete(btc.seen, card)
		}
	}
}

// resetBtCodecTries: the user changed the level, let every level be tried
// again.
func resetBtCodecTries() {
	btc.Lock()
	btc.tried = map[string]bool{}
	btc.Unlock()
}
