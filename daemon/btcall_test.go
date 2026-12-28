package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// The user chooses Standard: in a call that waits, also when nothing plays.
func TestTheChoiceWaitsForTheEndOfACall(t *testing.T) {
	for _, call := range []bool{true, false} {
		useFakeSound(t)
		const card = "bluez_card.00_11_22_AA_BB_CC"
		key := cardAddr(card)
		group, corked := "player", "yes"
		if call {
			group, corked = "othercall", "no"
		}
		var l sync.Mutex
		switched := false
		usePactl(t, func(a ...string) (string, error) {
			l.Lock()
			defer l.Unlock()
			switch s := strings.Join(a, " "); {
			case s == "list cards":
				return "Card #1\n\tName: " + card + "\n\tProperties:\n\t\tdevice.description = \"Buds\"\n\tProfiles:\n\t\ta2dp_sink: x\n\tActive Profile: a2dp_sink\n", nil
			case s == "list sinks":
				return strings.Replace(btRouteSinks, "PROFILE", "a2dp_sink", 1), nil
			case s == "list sink-inputs":
				return "Sink Input #6\n\tSink: 1\n\tCorked: " + corked + "\n\tProperties:\n\t\tpolicy.group = \"" + group + "\"\n", nil
			case strings.Contains(s, "switch-codec"):
				switched = true
			case strings.HasSuffix(s, "get-codec"):
				if switched {
					return "\"sbc\"\n", nil
				}
				return "\"sbc_xq_453\"\n", nil
			}
			return "", nil
		})
		old := bluez
		bluez = stubBluez{func() btDeviceInfo { return btDeviceInfo{adapter: -1, transport: "idle"} }}
		looks.changed(true)
		btc.Lock()
		btc.seen = map[string]time.Time{card: time.Now().Add(-time.Minute)}
		btc.judged = map[string]string{card: "sbc_xq_453"}
		btc.Unlock()
		wantLevel(key, "sbc")
		checkBtCodec()
		l.Lock()
		if switched == call {
			t.Errorf("call %v: switched %v", call, switched)
		}
		l.Unlock()
		if ok := levelWanted(key) != ""; ok != call {
			t.Errorf("call %v: still to be done %v", call, ok)
		}
		btc.Lock()
		btc.seen, btc.judged, btc.switched = nil, nil, nil
		btc.Unlock()
		wantLevel(key, "")
		bluez = old
	}
}
