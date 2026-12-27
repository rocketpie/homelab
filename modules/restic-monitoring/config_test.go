package main

import (
	"testing"
	"time"
)

func TestParseStaleAgeAcceptsHoursAndDays(t *testing.T) {
	cases := map[string]time.Duration{
		"1h":  time.Hour,
		"36h": 36 * time.Hour,
		"2d":  48 * time.Hour,
		"7d":  7 * 24 * time.Hour,
	}
	for input, expected := range cases {
		actual, err := parseStaleAge(input)
		if err != nil {
			t.Fatalf("parseStaleAge(%q): %v", input, err)
		}
		if actual != expected {
			t.Fatalf("parseStaleAge(%q) = %s, expected %s", input, actual, expected)
		}
	}
}

func TestParseStaleAgeRejectsInvalidValues(t *testing.T) {
	for _, input := range []string{"", "0h", "1w", "1.5d", "d", "-2h", "2H", "  ", "2"} {
		if _, err := parseStaleAge(input); err == nil {
			t.Fatalf("parseStaleAge(%q) unexpectedly succeeded", input)
		}
	}
}

func TestParseConfigValidatesInputs(t *testing.T) {
	valid := Config{
		ListenAddress: ":5747",
		Repositories: []RepoConfig{{
			Repo:              "dockerhost2/immich",
			LocalPath:         "/media/backups/restic-data/dockerhost2/immich",
			PasswordEnvFile:   "/etc/restic-retention/repos.d/dockerhost2__immich.env",
			StaleWarningAfter: "2d",
		}},
	}
	parsed, err := parseConfig(valid)
	if err != nil {
		t.Fatalf("parseConfig(valid): %v", err)
	}
	if parsed.CheckInterval != defaultCheckInterval || parsed.CheckMaxAge != defaultCheckMaxAge ||
		parsed.CommandTimeout != defaultCommandTimeout || parsed.ResticBinary != defaultResticBinary {
		t.Fatalf("unexpected defaults: %+v", parsed)
	}
	if len(parsed.Repositories) != 1 || parsed.Repositories[0].StaleWarningAfter != 48*time.Hour {
		t.Fatalf("unexpected repositories: %+v", parsed.Repositories)
	}

	invalid := []Config{
		{ListenAddress: "", Repositories: valid.Repositories},
		{ListenAddress: "10.13.0.13", Repositories: valid.Repositories},
		{ListenAddress: "10.13.0.13:70000", Repositories: valid.Repositories},
		{ListenAddress: "10.13.0.13:8080"},
		{ListenAddress: "10.13.0.13:8080", CheckInterval: "nope", Repositories: valid.Repositories},
		{ListenAddress: "10.13.0.13:8080", Rclone: &RcloneConfig{StaleAfter: "2w"}, Repositories: valid.Repositories},
		{ListenAddress: "10.13.0.13:8080", Repositories: []RepoConfig{
			valid.Repositories[0],
			valid.Repositories[0],
		}},
		{ListenAddress: "10.13.0.13:8080", Repositories: []RepoConfig{{
			Repo:              "dockerhost2/immich",
			LocalPath:         "/media/backups/restic-data/dockerhost2/immich",
			PasswordEnvFile:   "/etc/restic-retention/repos.d/dockerhost2__immich.env",
			StaleWarningAfter: "2w",
		}}},
	}
	for _, raw := range invalid {
		if _, err := parseConfig(raw); err == nil {
			t.Fatalf("parseConfig(%+v) unexpectedly succeeded", raw)
		}
	}
}
