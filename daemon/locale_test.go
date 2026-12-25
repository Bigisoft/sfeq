package main

import (
	"context"
	"testing"
)

func envMap(env []string) map[string]int {
	m := map[string]int{}
	for _, kv := range env {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				m[kv[:i]]++
				break
			}
		}
	}
	return m
}

func TestCLocaleEnvReplacesEveryLocaleVariable(t *testing.T) {
	in := []string{"HOME=/home/u", "LANG=de_DE.utf8", "LANGUAGE=de:en", "LC_MESSAGES=de_DE.utf8",
		"LC_NUMERIC=de_DE.utf8", "LC_ALL=de_DE.utf8", "XDG_RUNTIME_DIR=/run/user/100000"}
	out := cLocaleEnv(in)
	got := map[string]string{}
	for _, kv := range out {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				got[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if got["LC_ALL"] != "C" || got["LANG"] != "C" {
		t.Fatalf("want LC_ALL=C and LANG=C, got %v", out)
	}
	for _, k := range []string{"LANGUAGE", "LC_MESSAGES", "LC_NUMERIC"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s still set: %v", k, out)
		}
	}
	if got["HOME"] != "/home/u" || got["XDG_RUNTIME_DIR"] != "/run/user/100000" {
		t.Errorf("other variables lost: %v", out)
	}
	for k, n := range envMap(out) {
		if n != 1 {
			t.Errorf("%s set %d times", k, n)
		}
	}
}

func TestPactlCommandsRunInTheCLocale(t *testing.T) {
	t.Setenv("LANG", "de_DE.utf8")
	t.Setenv("LC_MESSAGES", "de_DE.utf8")
	for name, cmd := range map[string]interface{ Environ() []string }{
		"pactl":     pactlCommand(context.Background(), "list", "sinks"),
		"subscribe": pactlCommand(nil, "subscribe"),
	} {
		got := map[string]string{}
		for _, kv := range cmd.Environ() {
			for i := 0; i < len(kv); i++ {
				if kv[i] == '=' {
					got[kv[:i]] = kv[i+1:]
					break
				}
			}
		}
		if got["LC_ALL"] != "C" || got["LANG"] != "C" || got["LC_MESSAGES"] != "" {
			t.Errorf("%s: pactl would run translated: LANG=%q LC_ALL=%q LC_MESSAGES=%q",
				name, got["LANG"], got["LC_ALL"], got["LC_MESSAGES"])
		}
	}
}
