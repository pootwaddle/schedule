package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig puts yaml and the .bats it names in a temp folder.
func writeConfig(t *testing.T, yml string, bats ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, b := range bats {
		if err := os.WriteFile(filepath.Join(dir, b), []byte("@echo off\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "schedule.yaml")
	if err := os.WriteFile(path, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfigValid(t *testing.T) {
	path := writeConfig(t, `
heartbeat: 10m
jobs:
  - name: A
    bat: a.bat
    daily: ["03:33:10", "11:59"]
  - name: B
    bat: a.bat
    weekly: { days: [Monday, friday], at: ["06:20:15"] }
  - name: C
    bat: a.bat
    monthly: { days: [1, -1], at: ["04:10:00"] }
  - name: D
    bat: a.bat
    every: 2m
  - name: E
    bat: a.bat
    cron: "3 3 3-21 * * *"
  - name: F
    bat: a.bat
    every: 5m
    disabled: true
  - name: G
    bat: a.bat
    every: 5m
    check: { zip: "g_*.zip", mai: true, done: g, done_per_run: 2, min: 200 }
`, "a.bat")
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.heartbeatEvery.Minutes() != 10 {
		t.Errorf("heartbeat = %v", cfg.heartbeatEvery)
	}
	if got := len(cfg.enabled()); got != 6 {
		t.Errorf("enabled = %d, want 6", got)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	cases := []struct {
		name, job, want string
	}{
		{"misspelled key", "    bat: a.bat\n    daly: [\"01:00:00\"]", "daly"},
		{"two schedules", "    bat: a.bat\n    daily: [\"01:00:00\"]\n    every: 5m", "exactly one"},
		{"no schedule", "    bat: a.bat", "exactly one"},
		{"bad time", "    bat: a.bat\n    daily: [\"25:00:00\"]", "HH:MM:SS"},
		{"short interval", "    bat: a.bat\n    every: 30s", "at least 1m"},
		{"bad weekday", "    bat: a.bat\n    weekly: { days: [funday], at: [\"01:00:00\"] }", "funday"},
		{"bad month day", "    bat: a.bat\n    monthly: { days: [32], at: [\"01:00:00\"] }", "1-31"},
		{"five-field cron", "    bat: a.bat\n    cron: \"3 3-21 * * *\"", "six fields"},
		{"bad cron", "    bat: a.bat\n    cron: \"3 3 99 * * *\"", "A"},
		{"missing bat", "    bat: nope.bat\n    every: 5m", "not found"},
		{"disabled is still checked", "    bat: a.bat\n    every: 30s\n    disabled: true", "at least 1m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeConfig(t, "jobs:\n  - name: A\n"+c.job+"\n", "a.bat")
			_, err := loadConfig(path)
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q doesn't mention %q", err, c.want)
			}
		})
	}
}

func TestLoadConfigDuplicateName(t *testing.T) {
	path := writeConfig(t, `
jobs:
  - name: A
    bat: a.bat
    every: 5m
  - name: A
    bat: a.bat
    every: 7m
`, "a.bat")
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("err = %v, want duplicate name", err)
	}
}

func TestLoadConfigBadHeartbeat(t *testing.T) {
	path := writeConfig(t, "heartbeat: 10s\njobs:\n  - name: A\n    bat: a.bat\n    every: 5m\n", "a.bat")
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), "heartbeat") {
		t.Errorf("err = %v, want heartbeat error", err)
	}
}
