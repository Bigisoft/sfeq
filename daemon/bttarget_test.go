package main

import "testing"

func TestPickTarget(t *testing.T) {
	for _, c := range []struct {
		name      string
		in        btTargetIn
		want, why string
	}{
		{"global level", btTargetIn{global: "sbc_xq_453"}, "sbc_xq_453", "default"},
		{"global standard", btTargetIn{global: "sbc"}, "sbc", "default"},
		{"unknown global is standard", btTargetIn{global: "aptx"}, "sbc", "default"},
		{"listed device kept at standard", btTargetIn{global: "sbc_xq_552", noXQ: true}, "sbc", "quirk"},
		{"the user's choice beats the list", btTargetIn{global: "sbc", choice: "sbc_xq_453", noXQ: true}, "sbc_xq_453", "choice"},
		{"the user's standard beats the global level", btTargetIn{global: "sbc_xq_552", choice: "sbc"}, "sbc", "choice"},
		{"refused level steps down", btTargetIn{global: "sbc_xq_552", proven: []string{"sbc_xq_552"}, refused: []string{"sbc_xq_552"}}, "sbc_xq_453", "refused"},
		{"both refused", btTargetIn{global: "sbc_xq_552", refused: []string{"sbc_xq_552", "sbc_xq_453"}}, "sbc", "refused"},
		{"refused lower level does not matter", btTargetIn{global: "sbc_xq_552", proven: []string{"sbc_xq_552"}, refused: []string{"sbc_xq_453"}}, "sbc_xq_552", "default"},
		{"no dual channel: no XQ", btTargetIn{global: "sbc_xq_552", capsKnown: true}, "sbc", "nodual"},
		{"no dual channel beats the user's choice", btTargetIn{global: "sbc", choice: "sbc_xq_453", capsKnown: true}, "sbc", "nodual"},
		{"dual channel: XQ", btTargetIn{global: "sbc_xq_453", capsKnown: true, dual: true}, "sbc_xq_453", "default"},
		{"unknown capabilities: as before", btTargetIn{global: "sbc_xq_453"}, "sbc_xq_453", "default"},
		{"above the A2DP limit: never by itself", btTargetIn{global: "sbc_xq_552"}, "sbc_xq_453", "unproven"},
		{"above the limit, but it worked on this device", btTargetIn{global: "sbc_xq_552", proven: []string{"sbc_xq_552"}}, "sbc_xq_552", "default"},
		{"above the limit, the user's choice", btTargetIn{global: "sbc", choice: "sbc_xq_552"}, "sbc_xq_552", "choice"},
		{"not above the limit, and the lower one failed", btTargetIn{global: "sbc_xq_552", failed: []string{"sbc_xq_453"}}, "sbc", "failed"},
	} {
		got, why := pickTarget(c.in)
		if got != c.want || why != c.why {
			t.Errorf("%s: %s (%s), want %s (%s)", c.name, got, why, c.want, c.why)
		}
	}
}

func TestNextSwitch(t *testing.T) {
	none := func(string) bool { return false }
	all := func(string) bool { return true }
	only := func(c string) func(string) bool { return func(x string) bool { return x == c } }
	for _, c := range []struct {
		name, have, target string
		tried              func(string) bool
		want               string
	}{
		{"already there", "sbc", "sbc", none, ""},
		{"up to the target", "sbc", "sbc_xq_552", none, "sbc_xq_552"},
		{"tried target: next lower", "sbc", "sbc_xq_552", only("sbc_xq_552"), "sbc_xq_453"},
		{"all tried: stay", "sbc", "sbc_xq_552", all, ""},
		{"never below what plays", "sbc_xq_453", "sbc_xq_552", only("sbc_xq_552"), ""},
		{"step down although tried", "sbc_xq_552", "sbc", all, "sbc"},
		{"step down one level although tried", "sbc_xq_552", "sbc_xq_453", all, "sbc_xq_453"},
		{"unknown codec: leave it alone", "aptx", "sbc", none, ""},
	} {
		if got := nextSwitch(c.have, c.target, c.tried); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCardAddr(t *testing.T) {
	for in, want := range map[string]string{
		"bluez_card.00_11_22_AA_bb_CC":   "00:11:22:AA:BB:CC",
		"bluez_card.00_11_22_AA_BB":      "",
		"bluez_card.00_11_22_AA_BB_GG":   "",
		"alsa_card.0":                    "",
		"bluez_card.00_11_22_AA_BB_CC.1": "",
	} {
		if got := cardAddr(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
