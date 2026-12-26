package main

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
)

// The restart runs from a button with that name, not from a tap on the
// notification itself.
func TestRestartNotification(t *testing.T) {
	act := remoteAction("org.sfeq", "/org/sfeq", "org.sfeq", "RestartSound", "notification")
	actions, hints := notificationAction("restart", "Restart sound", act)
	if !slices.Equal(actions, []string{"restart", "Restart sound"}) {
		t.Errorf("actions %q", actions)
	}
	v, ok := hints["x-nemo-remote-action-restart"]
	if _, tap := hints["x-nemo-remote-action-default"]; tap || !ok {
		t.Fatalf("hints %v", hints)
	}
	f := strings.Fields(v.Value().(string))
	if len(f) != 5 || strings.Join(f[:4], " ") != "org.sfeq /org/sfeq org.sfeq RestartSound" {
		t.Fatalf("action %q", f)
	}
	if b, err := base64.StdEncoding.DecodeString(f[4]); err != nil || !slices.Equal(b, qvariantString("notification")) {
		t.Errorf("argument %q %v", f[4], err)
	}
	if actions, hints := notificationAction("default", "", ""); len(actions) != 0 || len(hints) != 0 {
		t.Errorf("no action wanted: %v %v", actions, hints)
	}
}
