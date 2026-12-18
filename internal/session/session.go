// Package session runs a profile: it moves through the stages, evaluates the
// alerts and keeps the log of what happened. The Session type is a pure
// state machine driven by Step; the Manager adds the clock, the sensor, the
// persistence and the event bus.
package session

import (
	"fmt"
	"time"

	"github.com/jtyr/tempreader/v2/internal/estimate"
	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sensor"
)

// Status of a session.
type Status string

// Session statuses.
const (
	Running  Status = "running"
	Waiting  Status = "waiting"
	Finished Status = "finished"
	Stopped  Status = "stopped"
)

// Kinds of the log entries.
const (
	KindStart   = "start"
	KindStage   = "stage"
	KindBand    = "band"
	KindReturn  = "return"
	KindAlert   = "alert"
	KindInfo    = "info"
	KindWait    = "wait"
	KindDone    = "done"
	KindStop    = "stop"
	KindAck     = "ack"
	KindSensor  = "sensor"
	KindAdvance = "advance"
)

// Timeouts of the sensor readings.
const (
	// freshness is how old a reading can be to be used.
	freshness = 10 * time.Second
	// sensorTimeout is how long the sensor can be silent before the
	// session alerts.
	sensorTimeout = 30 * time.Second
)

// LogEntry is one event of the session.
type LogEntry struct {
	Time     time.Time `json:"time"`
	Stage    int       `json:"stage"`
	Kind     string    `json:"kind"`
	Message  string    `json:"message"`
	Priority string    `json:"priority"`
	Temp     *float64  `json:"temp,omitempty"`
	// Notify tells whether the entry is sent as a notification.
	Notify bool `json:"notify"`
	// Ack tells whether it is a repeating alert that can be acknowledged.
	Ack bool `json:"ack,omitempty"`
	// Advance tells whether the session waits for a manual advance.
	Advance bool `json:"advance,omitempty"`
}

// AlertState is the runtime state of an alert.
type AlertState struct {
	// Active is true while the condition of an above, below or repeating
	// remaining alert holds after it fired.
	Active bool `json:"active,omitempty"`
	// Done is true once an at or remaining alert fired.
	Done     bool      `json:"done,omitempty"`
	Acked    bool      `json:"acked,omitempty"`
	LastSent time.Time `json:"lastSent,omitzero"`
	Count    int       `json:"count,omitempty"`
}

// StageState is the runtime state of a stage.
type StageState struct {
	Started   time.Time `json:"started,omitzero"`
	Ended     time.Time `json:"ended,omitzero"`
	StartTemp *float64  `json:"startTemp,omitempty"`
	// Direction of a reach stage: 1 when heating, -1 when cooling.
	Direction int `json:"direction,omitempty"`
	// Elapsed is the counted time of a hold or timer stage in seconds.
	Elapsed     float64      `json:"elapsed"`
	BandEntered bool         `json:"bandEntered,omitempty"`
	InBand      bool         `json:"inBand,omitempty"`
	Alerts      []AlertState `json:"alerts"`
}

// Session is a run of a profile.
type Session struct {
	ID      string           `json:"id"`
	Profile *profile.Profile `json:"profile"`
	Sensor  string           `json:"sensor"`
	Status  Status           `json:"status"`
	Started time.Time        `json:"started"`
	Ended   time.Time        `json:"ended,omitzero"`
	Stage   int              `json:"stage"`
	Stages  []StageState     `json:"stages"`
	Log     []LogEntry       `json:"log"`

	LastTick    time.Time `json:"lastTick"`
	LastReading time.Time `json:"lastReading,omitzero"`
	Temp        *float64  `json:"temp,omitempty"`
	SensorLost  bool      `json:"sensorLost,omitempty"`

	// HeatRate is the last measured heating rate in °C per second.
	HeatRate float64 `json:"heatRate,omitempty"`
	// Cooling is the cooling model, fitted to the measured cooling.
	Cooling estimate.Cooling `json:"cooling"`
}

// New starts a session of the profile (which is prepared for the session).
func New(id string, p *profile.Profile, sensorID string, ambient float64, now time.Time) *Session {
	p = p.Prepare()
	s := &Session{
		ID:       id,
		Profile:  p,
		Sensor:   sensorID,
		Status:   Running,
		Started:  now,
		Stages:   make([]StageState, len(p.Stages)),
		LastTick: now,
		Cooling:  estimate.Cooling{Ambient: ambient, K: estimate.DefaultK},
	}

	first := &p.Stages[0]
	s.log(now, KindStart, profile.PriorityLow, true,
		fmt.Sprintf("Started %s. %s %s.", p.Name, first.Name, first.Summary()))
	s.startStage(0, now)

	return s
}

// Active tells whether the session is still running.
func (s *Session) Active() bool {
	return s.Status == Running || s.Status == Waiting
}

// NeedsAck tells whether a repeating alert waits for an acknowledgement.
func (s *Session) NeedsAck() bool {
	if s.Status != Running {
		return false
	}

	for i, as := range s.Stages[s.Stage].Alerts {
		if as.Active && !as.Acked && s.Profile.Stages[s.Stage].Alerts[i].Repeat > 0 {
			return true
		}
	}

	return false
}

func (s *Session) log(now time.Time, kind, priority string, notify bool, msg string) *LogEntry {
	e := LogEntry{Time: now, Stage: s.Stage, Kind: kind, Message: msg, Priority: priority, Notify: notify}
	if s.Temp != nil {
		v := *s.Temp
		e.Temp = &v
	}

	s.Log = append(s.Log, e)

	return &s.Log[len(s.Log)-1]
}

func (s *Session) startStage(i int, now time.Time) {
	s.Stage = i
	s.Stages[i] = StageState{
		Started: now,
		Alerts:  make([]AlertState, len(s.Profile.Stages[i].Alerts)),
	}

	if s.Temp != nil && now.Sub(s.LastReading) < freshness {
		s.initStage(*s.Temp)
	}
}

// initStage records the starting temperature of the stage.
func (s *Session) initStage(v float64) {
	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]
	st.StartTemp = &v

	if stage.Type == profile.Reach {
		st.Direction = 1
		if v >= *stage.Target {
			st.Direction = -1
		}
	}
}

// Step advances the session to now with the latest reading (nil when there
// is none). It returns the number of the new log entries.
func (s *Session) Step(now time.Time, r *sensor.Reading) int {
	if !s.Active() {
		return 0
	}

	n := len(s.Log)
	dt := max(now.Sub(s.LastTick), 0)
	s.LastTick = now

	var v *float64

	if r != nil && now.Sub(r.Time) < freshness {
		t := r.Temp
		v, s.Temp, s.LastReading = &t, &t, r.Time

		if s.SensorLost {
			s.SensorLost = false
			s.log(now, KindSensor, profile.PriorityDefault, true, "The sensor is back.")
		}
	} else if last := s.lastSeen(); !s.SensorLost && now.Sub(last) > sensorTimeout {
		s.SensorLost = true
		s.log(now, KindSensor, profile.PriorityUrgent, true,
			fmt.Sprintf("No reading from the sensor for %s.", profile.FormatDuration(now.Sub(last))))
	}

	if s.Status == Waiting {
		return len(s.Log) - n
	}

	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]

	if s.counting() {
		st.Elapsed += dt.Seconds()
	}

	if v != nil {
		if st.StartTemp == nil {
			s.initStage(*v)
		}

		if stage.Type == profile.Hold {
			s.updateBand(now, *v)
		}

		s.tempAlerts(now, *v)
	}

	s.timeAlerts(now)
	s.repeatAlerts(now)

	switch stage.Type {
	case profile.Reach:
		if v != nil && (st.Direction > 0 && *v >= *stage.Target || st.Direction < 0 && *v <= *stage.Target) {
			s.complete(now, fmt.Sprintf("%s: reached %s °C.", stage.Name, profile.FormatTemp(*stage.Target)))
		}
	default:
		if st.Elapsed >= time.Duration(stage.Duration).Seconds() {
			s.complete(now, fmt.Sprintf("%s: %s done.", stage.Name,
				profile.FormatDuration(time.Duration(stage.Duration))))
		}
	}

	return len(s.Log) - n
}

func (s *Session) lastSeen() time.Time {
	if s.LastReading.IsZero() {
		return s.Started
	}

	return s.LastReading
}

// counting tells whether the timer of the current stage runs.
func (s *Session) counting() bool {
	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]

	switch stage.Type {
	case profile.Timer:
		return true
	case profile.Hold:
		return st.BandEntered && (st.InBand || stage.OnExit == profile.ExitContinue)
	}

	return false
}

func (s *Session) updateBand(now time.Time, v float64) {
	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]
	lo, hi, h := *stage.Min, *stage.Max, stage.Hyst()
	in := v >= lo && v <= hi

	switch {
	case !st.BandEntered:
		if in {
			st.BandEntered, st.InBand = true, true
			s.log(now, KindBand, profile.PriorityLow, false,
				fmt.Sprintf("In the band at %.1f °C, the %s timer started.", v,
					profile.FormatDuration(time.Duration(stage.Duration))))
		}
	case st.InBand:
		if v < lo-h || v > hi+h {
			st.InBand = false

			switch stage.OnExit {
			case profile.ExitRestart:
				st.Elapsed = 0
			case profile.ExitPause:
			default:
				return
			}

			s.log(now, KindBand, profile.PriorityLow, false,
				fmt.Sprintf("Left the band, the timer is %sed.", map[string]string{
					profile.ExitPause: "paus", profile.ExitRestart: "restart",
				}[stage.OnExit]))
		}
	case in:
		st.InBand = true
		s.log(now, KindReturn, profile.PriorityDefault, stage.NotifyReturn,
			fmt.Sprintf("Back in the band at %.1f °C.", v))
	}
}

func (s *Session) tempAlerts(now time.Time, v float64) {
	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]
	h := stage.Hyst()

	for i := range stage.Alerts {
		a, as := &stage.Alerts[i], &st.Alerts[i]
		if a.Band && !st.BandEntered {
			continue
		}

		switch {
		case a.At != nil:
			if as.Done {
				continue
			}

			up := st.Direction > 0
			if stage.Type != profile.Reach {
				up = *st.StartTemp < *a.At
			}

			if up && v >= *a.At || !up && v <= *a.At {
				as.Done = true
				s.fire(now, a, as)
			}
		case a.Above != nil:
			if !as.Active && v > *a.Above+h {
				as.Active, as.Acked = true, false
				s.fire(now, a, as)
			} else if as.Active && v <= *a.Above {
				as.Active = false
			}
		case a.Below != nil:
			if !as.Active && v < *a.Below-h {
				as.Active, as.Acked = true, false
				s.fire(now, a, as)
			} else if as.Active && v >= *a.Below {
				as.Active = false
			}
		}
	}
}

func (s *Session) timeAlerts(now time.Time) {
	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]
	if stage.Type == profile.Reach || stage.Type == profile.Hold && !st.BandEntered {
		return
	}

	left := time.Duration(stage.Duration).Seconds() - st.Elapsed

	for i := range stage.Alerts {
		a, as := &stage.Alerts[i], &st.Alerts[i]
		if a.Remaining == 0 || as.Done || left > time.Duration(a.Remaining).Seconds() || left <= 0 {
			continue
		}

		as.Done, as.Active = true, a.Repeat > 0
		s.fire(now, a, as)
	}
}

func (s *Session) repeatAlerts(now time.Time) {
	st, stage := &s.Stages[s.Stage], &s.Profile.Stages[s.Stage]

	for i := range stage.Alerts {
		a, as := &stage.Alerts[i], &st.Alerts[i]
		if a.Repeat > 0 && as.Active && !as.Acked && now.Sub(as.LastSent) >= time.Duration(a.Repeat) {
			s.fire(now, a, as)
		}
	}
}

func (s *Session) fire(now time.Time, a *profile.Alert, as *AlertState) {
	as.LastSent = now
	as.Count++

	msg := a.Message
	if as.Count > 1 {
		msg = fmt.Sprintf("%s (reminder %d)", msg, as.Count-1)
	}

	// The above and below alerts are warnings, the at and remaining ones
	// are reminders.
	kind := KindInfo
	if a.Above != nil || a.Below != nil {
		kind = KindAlert
	}

	e := s.log(now, kind, a.Priority, true, msg)
	e.Ack = a.Repeat > 0
}

// complete ends the current stage.
func (s *Session) complete(now time.Time, reason string) {
	s.endStage(now)

	stage := &s.Profile.Stages[s.Stage]

	switch next := s.Stage + 1; {
	case next == len(s.Profile.Stages):
		s.finish(now, reason)
	case stage.Advance == profile.AdvanceManual:
		s.Status = Waiting
		n := &s.Profile.Stages[next]
		e := s.log(now, KindWait, profile.PriorityHigh, true,
			fmt.Sprintf("%s Confirm to continue with %s %s.", reason, n.Name, n.Summary()))
		e.Advance = true
	default:
		s.startStage(next, now)
		n := &s.Profile.Stages[next]
		s.log(now, KindStage, profile.PriorityHigh, true, fmt.Sprintf("%s Next: %s %s.", reason, n.Name, n.Summary()))
	}
}

func (s *Session) endStage(now time.Time) {
	st := &s.Stages[s.Stage]
	st.Ended = now

	for i := range st.Alerts {
		st.Alerts[i].Active = false
	}
}

func (s *Session) finish(now time.Time, reason string) {
	s.Status, s.Ended = Finished, now
	s.log(now, KindDone, profile.PriorityHigh, true, fmt.Sprintf("%s %s finished.", reason, s.Profile.Name))
}

// Advance moves on to the next stage: it confirms a manual transition or
// skips the current stage.
func (s *Session) Advance(now time.Time) error {
	switch s.Status {
	case Waiting:
		s.Status = Running
	case Running:
		stage := &s.Profile.Stages[s.Stage]
		s.endStage(now)

		if s.Stage+1 == len(s.Profile.Stages) {
			s.finish(now, "Skipped "+stage.Name+".")
			return nil
		}

		s.log(now, KindAdvance, profile.PriorityDefault, false, "Skipped "+stage.Name+".")
	default:
		return ErrNotActive
	}

	s.startStage(s.Stage+1, now)
	n := &s.Profile.Stages[s.Stage]
	s.log(now, KindStage, profile.PriorityDefault, false, fmt.Sprintf("Started %s %s.", n.Name, n.Summary()))

	return nil
}

// Ack acknowledges the repeating alerts. It returns how many there were.
func (s *Session) Ack(now time.Time) (int, error) {
	if !s.Active() {
		return 0, ErrNotActive
	}

	n := 0

	for i := range s.Stages[s.Stage].Alerts {
		as := &s.Stages[s.Stage].Alerts[i]
		if as.Active && !as.Acked && s.Profile.Stages[s.Stage].Alerts[i].Repeat > 0 {
			as.Acked = true
			n++
		}
	}

	if n > 0 {
		s.log(now, KindAck, profile.PriorityLow, false, "Alert acknowledged.")
	}

	return n, nil
}

// Stop stops the session.
func (s *Session) Stop(now time.Time) error {
	if !s.Active() {
		return ErrNotActive
	}

	if s.Stages[s.Stage].Ended.IsZero() {
		s.endStage(now)
	}

	s.Status, s.Ended = Stopped, now
	s.log(now, KindStop, profile.PriorityLow, true, s.Profile.Name+" stopped.")

	return nil
}
