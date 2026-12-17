package profile_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/profile"
)

func TestParseDefaults(t *testing.T) {
	p, err := profile.Parse("tea", []byte(`
name: Tea
stages:
  - name: Hold
    type: hold
    min: 80
    max: 85
    duration: 3m
    alerts:
      - remaining: 30s
`))
	if err != nil {
		t.Fatal(err)
	}

	s := p.Stages[0]
	if s.OnExit != profile.ExitContinue || s.Advance != profile.AdvanceAuto || s.Hyst() != profile.DefaultHysteresis {
		t.Errorf("defaults: onExit=%q advance=%q hysteresis=%v", s.OnExit, s.Advance, s.Hyst())
	}

	if a := s.Alerts[0]; a.Priority != profile.PriorityHigh || a.Message != "30 s left." {
		t.Errorf("alert defaults: %+v", a)
	}

	if got := s.Summary(); got != "80–85 °C for 3 min" {
		t.Errorf("summary = %q", got)
	}

	// The automatic band alerts are added to the session copy only.
	if n := len(p.Prepare().Stages[0].Alerts); n != 3 || len(p.Stages[0].Alerts) != 1 {
		t.Errorf("prepared alerts = %d, original = %d", n, len(p.Stages[0].Alerts))
	}
}

func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ yaml, err string }{
		{"stages: []", "name is required"},
		{"name: X", "at least one stage"},
		{"name: X\nstages:\n  - name: A\n    type: boil", "unknown type"},
		{"name: X\nstages:\n  - name: A\n    type: reach", "target is required"},
		{"name: X\nstages:\n  - name: A\n    type: hold\n    min: 5\n    max: 4\n    duration: 1m", "min must be lower"},
		{"name: X\nstages:\n  - name: A\n    type: timer\n    duration: 1x", "invalid duration"},
		{"name: X\nstages:\n  - name: A\n    type: reach\n    target: 1\n    onExit: pause", "only for hold"},
		{"name: X\nstages:\n  - name: A\n    type: reach\n    target: 1\n    alerts:\n      - at: 1\n        below: 2", "exactly one"},
		{"name: X\nstages:\n  - name: A\n    type: reach\n    target: 1\n    alerts:\n      - remaining: 1m", "only for hold and timer"},
		{"name: X\nstages:\n  - name: A\n    type: reach\n    target: 1\n    alerts:\n      - above: 1\n        repeat: 1s", "at least 10s"},
		{"name: X\nstages:\n  - name: A\n    type: reach\n    target: 1\n    colour: red", "field colour not found"},
	} {
		if _, err := profile.Parse("x", []byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: error = %v, want %q", tc.yaml, err, tc.err)
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("tea.yaml", "name: Tea\nstages:\n  - name: Steep\n    type: timer\n    duration: 3m\n")
	write("broken.yaml", "name: Broken\n")
	write("notes.txt", "ignored")

	s := &profile.Store{Dir: dir}

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}

	if len(list) != 2 || list[0].ID != "broken" || list[0].Error == "" || list[1].Name != "Tea" || list[1].Stages != 1 {
		t.Errorf("list = %+v", list)
	}

	if _, err := s.Get("../tea"); !errors.Is(err, profile.ErrNotFound) {
		t.Errorf("path traversal: error = %v", err)
	}

	if _, err := s.Get("broken"); !errors.Is(err, profile.ErrInvalid) {
		t.Errorf("broken: error = %v", err)
	}
}

func TestShippedProfiles(t *testing.T) {
	files, _ := filepath.Glob("../../contrib/profiles/*.yaml")
	if len(files) == 0 {
		t.Fatal("no shipped profiles")
	}

	s := &profile.Store{Dir: "../../contrib/profiles"}
	for _, f := range files {
		if _, err := s.Get(strings.TrimSuffix(filepath.Base(f), ".yaml")); err != nil {
			t.Error(err)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second:             "45 s",
		90 * time.Second:             "1 min 30 s",
		30 * time.Minute:             "30 min",
		time.Hour:                    "1 h",
		75*time.Minute + time.Second: "1 h 15 min",
	} {
		if got := profile.FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
