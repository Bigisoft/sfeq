package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// The user chooses Standard while High plays: at once, but not in a call.
func TestTheChoiceWaitsForTheEndOfACall(t *testing.T) {
	for _, call := range []bool{true, false} {
		useFakeSound(t)
		const card = "bluez_card.00_11_22_AA_BB_CC"
		key := cardAddr(card)
		group := "player"
		if call {
			group = "othercall"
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
				return "Sink Input #6\n\tSink: 1\n\tCorked: no\n\tProperties:\n\t\tpolicy.group = \"" + group + "\"\n", nil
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
		looks.changed(true)
		btc.Lock()
		btc.seen = map[string]time.Time{card: time.Now().Add(-time.Minute)}
		btc.judged = map[string]string{card: "sbc_xq_453"}
		btc.Unlock()
		wantLevel(key, "sbc", time.Now().Add(-btWantFor+20*time.Second))
		checkBtCodec()
		l.Lock()
		if switched == call {
			t.Errorf("call %v: switched %v", call, switched)
		}
		l.Unlock()
		if _, ok := levelWanted(key, time.Now().Add(time.Minute)); ok != call {
			t.Errorf("call %v: still to be done %v", call, ok)
		}
		stopRecover(key)
		btc.Lock()
		btc.seen, btc.judged, btc.auto, btc.switched = nil, nil, nil, nil
		btc.corrected = nil
		btc.Unlock()
		if w, ok := levelWanted(key, time.Now()); ok {
			levelDone(key, w)
		}
	}
}
