// Package profile loads and validates the temperature profiles: a sequence of
// stages (reach a temperature, hold it in a band, or count down a timer) with
// alerts.
package profile

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Stage types.
const (
	Reach = "reach"
	Hold  = "hold"
	Timer = "timer"
)

// What the timer of a hold stage does when the temperature leaves the band.
const (
	ExitContinue = "continue"
	ExitPause    = "pause"
	ExitRestart  = "restart"
)

// Ways to move on to the next stage.
const (
	AdvanceAuto   = "auto"
	AdvanceManual = "manual"
)

// Priorities of the alerts, the same as the ntfy priorities.
const (
	PriorityMin     = "min"
	PriorityLow     = "low"
	PriorityDefault = "default"
	PriorityHigh    = "high"
	PriorityUrgent  = "urgent"
)

// DefaultHysteresis is the default tolerance (in °C) of the thresholds.
const DefaultHysteresis = 0.2

var (
	// ErrNotFound is returned for a profile that does not exist.
	ErrNotFound = errors.New("profile not found")
	// ErrInvalid is returned for a profile file that is not valid.
	ErrInvalid = errors.New("invalid profile")
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Duration is a time.Duration written as a Go duration string (e.g. 30m).
type Duration time.Duration

// UnmarshalYAML parses the duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}

	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: invalid duration %q", n.Line, s)
	}

	*d = Duration(v)

	return nil
}

// MarshalText writes the duration as a string.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(time.Duration(d).String()), nil
}

// UnmarshalText parses the duration string (used for JSON).
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}

	*d = Duration(v)

	return nil
}

// Profile is a named sequence of stages.
type Profile struct {
	// ID is the file name without the extension.
	ID          string  `yaml:"-" json:"id"`
	Name        string  `yaml:"name" json:"name"`
	Description string  `yaml:"description,omitempty" json:"description,omitempty"`
	Stages      []Stage `yaml:"stages" json:"stages"`
}

// Stage is one step of a profile.
type Stage struct {
	Name         string   `yaml:"name" json:"name"`
	Type         string   `yaml:"type" json:"type"`
	Target       *float64 `yaml:"target,omitempty" json:"target,omitempty"`
	Min          *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max          *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	Duration     Duration `yaml:"duration,omitempty" json:"duration,omitempty"`
	Hysteresis   *float64 `yaml:"hysteresis,omitempty" json:"hysteresis,omitempty"`
	OnExit       string   `yaml:"onExit,omitempty" json:"onExit,omitempty"`
	NotifyReturn bool     `yaml:"notifyReturn,omitempty" json:"notifyReturn,omitempty"`
	Advance      string   `yaml:"advance,omitempty" json:"advance,omitempty"`
	Alerts       []Alert  `yaml:"alerts,omitempty" json:"alerts,omitempty"`
}

// Alert is a notification triggered by the temperature or the time.
type Alert struct {
	At        *float64 `yaml:"at,omitempty" json:"at,omitempty"`
	Above     *float64 `yaml:"above,omitempty" json:"above,omitempty"`
	Below     *float64 `yaml:"below,omitempty" json:"below,omitempty"`
	Remaining Duration `yaml:"remaining,omitempty" json:"remaining,omitempty"`
	Repeat    Duration `yaml:"repeat,omitempty" json:"repeat,omitempty"`
	Message   string   `yaml:"message,omitempty" json:"message,omitempty"`
	Priority  string   `yaml:"priority,omitempty" json:"priority,omitempty"`
	// Band marks the automatic too cold and too hot alerts of a hold stage.
	// They are active only once the temperature has entered the band.
	Band bool `yaml:"-" json:"band,omitempty"`
}

// Hyst returns the hysteresis of the stage.
func (s *Stage) Hyst() float64 {
	if s.Hysteresis == nil {
		return DefaultHysteresis
	}

	return *s.Hysteresis
}

// Summary describes the stage rule, e.g. "to 45 °C".
func (s *Stage) Summary() string {
	switch s.Type {
	case Reach:
		return "to " + FormatTemp(*s.Target) + " °C"
	case Hold:
		return FormatTemp(*s.Min) + "–" + FormatTemp(*s.Max) + " °C for " + FormatDuration(time.Duration(s.Duration))
	default:
		return "for " + FormatDuration(time.Duration(s.Duration))
	}
}

// FormatTemp formats a temperature without needless decimals.
func FormatTemp(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f", v)
	}

	return strings.TrimRight(fmt.Sprintf("%.2f", v), "0")
}

// FormatDuration formats a duration for people, e.g. "1 h 5 min".
func FormatDuration(d time.Duration) string {
	d = d.Round(time.Second)

	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d%time.Minute != 0 && d < 10*time.Minute:
		return fmt.Sprintf("%d min %d s", int(d.Minutes()), int(d.Seconds())%60)
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute).Minutes()))
	}

	m := int(d.Round(time.Minute).Minutes())
	if m%60 == 0 {
		return fmt.Sprintf("%d h", m/60)
	}

	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

// Parse decodes and validates a profile.
func Parse(id string, data []byte) (*Profile, error) {
	var p Profile

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	if err := dec.Decode(&p); err != nil {
		return nil, err
	}

	p.ID = id

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return &p, nil
}

// Validate checks the profile and fills in the defaults.
func (p *Profile) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("name is required")
	}

	if len(p.Stages) == 0 {
		return errors.New("at least one stage is required")
	}

	for i := range p.Stages {
		if err := p.Stages[i].validate(); err != nil {
			name := p.Stages[i].Name
			if name == "" {
				name = fmt.Sprintf("#%d", i+1)
			}

			return fmt.Errorf("stage %s: %w", name, err)
		}
	}

	return nil
}

func (s *Stage) validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return errors.New("name is required")
	}

	switch s.Type {
	case Reach:
		if s.Target == nil {
			return errors.New("target is required")
		}

		if s.Min != nil || s.Max != nil || s.Duration != 0 {
			return errors.New("min, max and duration are not allowed")
		}
	case Hold:
		if s.Min == nil || s.Max == nil {
			return errors.New("min and max are required")
		}

		if *s.Min >= *s.Max {
			return errors.New("min must be lower than max")
		}

		if s.Duration <= 0 {
			return errors.New("a positive duration is required")
		}

		if s.Target != nil {
			return errors.New("target is not allowed")
		}
	case Timer:
		if s.Duration <= 0 {
			return errors.New("a positive duration is required")
		}

		if s.Target != nil || s.Min != nil || s.Max != nil {
			return errors.New("target, min and max are not allowed")
		}
	default:
		return fmt.Errorf("unknown type %q (reach, hold or timer)", s.Type)
	}

	if s.Hysteresis != nil && (*s.Hysteresis < 0 || *s.Hysteresis > 5) {
		return errors.New("hysteresis must be between 0 and 5")
	}

	switch s.OnExit {
	case "":
		if s.Type == Hold {
			s.OnExit = ExitContinue
		}
	case ExitContinue, ExitPause, ExitRestart:
		if s.Type != Hold {
			return errors.New("onExit is allowed only for hold stages")
		}
	default:
		return fmt.Errorf("unknown onExit %q (continue, pause or restart)", s.OnExit)
	}

	if s.NotifyReturn && s.Type != Hold {
		return errors.New("notifyReturn is allowed only for hold stages")
	}

	switch s.Advance {
	case "":
		s.Advance = AdvanceAuto
	case AdvanceAuto, AdvanceManual:
	default:
		return fmt.Errorf("unknown advance %q (auto or manual)", s.Advance)
	}

	for i := range s.Alerts {
		if err := s.Alerts[i].validate(s); err != nil {
			return fmt.Errorf("alert #%d: %w", i+1, err)
		}
	}

	return nil
}

func (a *Alert) validate(s *Stage) error {
	n := 0

	for _, set := range []bool{a.At != nil, a.Above != nil, a.Below != nil, a.Remaining != 0} {
		if set {
			n++
		}
	}

	if n != 1 {
		return errors.New("exactly one of at, above, below and remaining is required")
	}

	if a.Remaining < 0 || a.Repeat < 0 {
		return errors.New("durations must be positive")
	}

	if a.Repeat != 0 && time.Duration(a.Repeat) < 10*time.Second {
		return errors.New("repeat must be at least 10s")
	}

	if a.Remaining != 0 {
		if s.Type == Reach {
			return errors.New("remaining is allowed only for hold and timer stages")
		}

		if a.Remaining >= s.Duration {
			return errors.New("remaining must be shorter than the stage duration")
		}
	}

	if a.At != nil && a.Repeat != 0 {
		return errors.New("repeat is not allowed for at alerts")
	}

	switch a.Priority {
	case "":
		a.Priority = PriorityHigh
	case PriorityMin, PriorityLow, PriorityDefault, PriorityHigh, PriorityUrgent:
	default:
		return fmt.Errorf("unknown priority %q", a.Priority)
	}

	if a.Message == "" {
		a.Message = a.defaultMessage()
	}

	return nil
}

func (a *Alert) defaultMessage() string {
	switch {
	case a.At != nil:
		return "Reached " + FormatTemp(*a.At) + " °C."
	case a.Above != nil:
		return "Above " + FormatTemp(*a.Above) + " °C."
	case a.Below != nil:
		return "Below " + FormatTemp(*a.Below) + " °C."
	default:
		return FormatDuration(time.Duration(a.Remaining)) + " left."
	}
}

// Prepare returns a copy of the profile for a session: the hold stages get
// the automatic too cold and too hot alerts unless the stage defines its own
// below or above alert.
func (p *Profile) Prepare() *Profile {
	c := *p
	c.Stages = make([]Stage, len(p.Stages))

	for i, s := range p.Stages {
		s.Alerts = append([]Alert(nil), s.Alerts...)

		if s.Type == Hold {
			var below, above bool

			for _, a := range s.Alerts {
				below = below || a.Below != nil
				above = above || a.Above != nil
			}

			if !below {
				s.Alerts = append(s.Alerts, Alert{Below: s.Min, Band: true, Priority: PriorityHigh,
					Message: "Too cold: below " + FormatTemp(*s.Min) + " °C."})
			}

			if !above {
				s.Alerts = append(s.Alerts, Alert{Above: s.Max, Band: true, Priority: PriorityHigh,
					Message: "Too hot: above " + FormatTemp(*s.Max) + " °C."})
			}
		}

		c.Stages[i] = s
	}

	return &c
}

// Threshold returns an ad-hoc profile with a single reach stage.
func Threshold(target float64) *Profile {
	return &Profile{
		ID:   "threshold",
		Name: "Reach " + FormatTemp(target) + " °C",
		Stages: []Stage{{
			Name:    "Reach " + FormatTemp(target) + " °C",
			Type:    Reach,
			Target:  &target,
			Advance: AdvanceAuto,
		}},
	}
}

// Store reads the profiles from a directory. The files are read on every
// call so the profiles can be edited without restarting the service.
type Store struct {
	Dir string
}

// Entry is a profile in the listing, or the error that made it invalid.
type Entry struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Stages      int    `json:"stages,omitempty"`
	Error       string `json:"error,omitempty"`
}

// List returns all profiles sorted by name, including the invalid ones.
func (s *Store) List() ([]Entry, error) {
	files, err := filepath.Glob(filepath.Join(s.Dir, "*.yaml"))
	if err != nil {
		return nil, err
	}

	list := make([]Entry, 0, len(files))

	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".yaml")
		if !idPattern.MatchString(id) {
			continue
		}

		p, err := s.Get(id)
		if err != nil {
			list = append(list, Entry{ID: id, Error: err.Error()})
			continue
		}

		list = append(list, Entry{ID: id, Name: p.Name, Description: p.Description, Stages: len(p.Stages)})
	}

	sort.Slice(list, func(i, j int) bool {
		a, b := list[i].Name, list[j].Name
		if a == b {
			return list[i].ID < list[j].ID
		}

		return a < b
	})

	return list, nil
}

// Get loads one profile.
func (s *Store) Get(id string) (*Profile, error) {
	if !idPattern.MatchString(id) {
		return nil, ErrNotFound
	}

	data, err := os.ReadFile(filepath.Join(s.Dir, id+".yaml")) //nolint:gosec // id is validated
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}

	p, err := Parse(id, data)
	if err != nil {
		return nil, fmt.Errorf("%w %s: %w", ErrInvalid, id, err)
	}

	return p, nil
}
