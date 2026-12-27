package main

import (
	"testing"
	"time"
)

func TestParseConfigDefaults(t *testing.T) {
	parsed, err := parseConfig(Config{ListenAddress: "10.13.0.12:5747"})
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if parsed.CheckInterval != defaultCheckInterval || parsed.CheckMaxAge != defaultCheckMaxAge {
		t.Fatalf("unexpected check defaults: %+v", parsed)
	}
	if parsed.CommandTimeout != defaultCommandTimeout || parsed.RunGrace != defaultRunGrace ||
		parsed.OverdueGrace != defaultOverdueGrace {
		t.Fatalf("unexpected grace defaults: %+v", parsed)
	}
	if parsed.SystemctlBinary != defaultSystemctlBinary || parsed.UpdateLogPath != defaultUpdateLogPath ||
		parsed.RebootRequiredFile != defaultRebootRequiredFile {
		t.Fatalf("unexpected path defaults: %+v", parsed)
	}
	if len(parsed.Timers) != 2 || parsed.Timers[0].Timer != "apt-daily.timer" ||
		parsed.Timers[1].Service != "apt-daily-upgrade.service" {
		t.Fatalf("unexpected default timers: %+v", parsed.Timers)
	}
}

func TestParseConfigRejectsInvalidValues(t *testing.T) {
	invalid := []Config{
		{},
		{ListenAddress: "10.13.0.12"},
		{ListenAddress: "10.13.0.12:70000"},
		{ListenAddress: "10.13.0.12:5747", CheckInterval: "nope"},
		{ListenAddress: "10.13.0.12:5747", CheckMaxAge: "0s"},
		{ListenAddress: "10.13.0.12:5747", RunGrace: "-1m"},
		{ListenAddress: "10.13.0.12:5747", Timers: []TimerConfig{{Name: "", Timer: "a", Service: "b"}}},
		{ListenAddress: "10.13.0.12:5747", Timers: []TimerConfig{
			{Name: "same", Timer: "a.timer", Service: "a.service"},
			{Name: "same", Timer: "b.timer", Service: "b.service"},
		}},
	}
	for _, raw := range invalid {
		if _, err := parseConfig(raw); err == nil {
			t.Fatalf("parseConfig(%+v) unexpectedly succeeded", raw)
		}
	}
}

func TestParseSystemdTimestamp(t *testing.T) {
	expected := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, input := range []string{
		"@1797768000",
		"1797768000",
		"2026-12-20T12:00:00Z",
		"Sun 2026-12-20 12:00:00 UTC",
	} {
		actual, err := parseSystemdTimestamp(input)
		if err != nil {
			t.Fatalf("parseSystemdTimestamp(%q): %v", input, err)
		}
		if !actual.Equal(expected) {
			t.Fatalf("parseSystemdTimestamp(%q) = %s, expected %s", input, actual, expected)
		}
	}
	for _, input := range []string{"", "n/a", "not-a-time"} {
		if _, err := parseSystemdTimestamp(input); err == nil {
			t.Fatalf("parseSystemdTimestamp(%q) unexpectedly succeeded", input)
		}
	}
}

func TestParseOptionalSystemdTimestamp(t *testing.T) {
	for _, input := range []string{"", " ", "n/a", "0"} {
		actual, err := parseOptionalSystemdTimestamp(input)
		if err != nil || !actual.IsZero() {
			t.Fatalf("parseOptionalSystemdTimestamp(%q) = %s, %v", input, actual, err)
		}
	}
}
