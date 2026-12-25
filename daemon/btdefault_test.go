package main

import "testing"

// A higher level is only ever the user's choice for one device: the level
// for all devices of earlier versions no longer raises any of them.
func TestNewDevicesStartAtStandard(t *testing.T) {
	useTempSettings(t, settings{Preset: "flat", BtCodec: "sbc_xq_552"})
	if got, why := pickTarget(btTargetIn{global: btCodecWanted()}); got != "sbc" || why != "default" {
		t.Errorf("a new device: %s (%s)", got, why)
	}
	if got, _ := pickTarget(btTargetIn{global: btCodecWanted(), choice: "sbc_xq_552"}); got != "sbc_xq_552" {
		t.Errorf("the user's choice for the device: %s", got)
	}
}
