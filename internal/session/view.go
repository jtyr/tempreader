package session

import (
	"math"
	"time"

	"github.com/jtyr/tempreader/v2/internal/estimate"
	"github.com/jtyr/tempreader/v2/internal/profile"
)

// Point is a point of the session history.
type Point struct {
	Time  time.Time
	Temp  float64
	Stage int
}

// MarshalJSON writes the point compactly as [unix milliseconds, temp, stage].
func (p Point) MarshalJSON() ([]byte, error) {
	return []byte("[" + itoa(p.Time.UnixMilli()) + "," + ftoa(p.Temp) + "," + itoa(int64(p.Stage)) + "]"), nil
}

// View is the session state as served by the API: the session with the
// estimates computed from its history.
type View struct {
	*Session

	// Trend is the temperature change in °C per minute.
	Trend *float64 `json:"trend,omitempty"`
	// NeedsAck tells whether a repeating alert waits for an acknowledgement.
	NeedsAck bool `json:"needsAck"`
	// Plan has the actual or expected start and end of each stage. The
	// times are missing when they cannot be estimated (yet).
	Plan []StagePlan `json:"plan"`
	// AlertETAs has the expected time of the upcoming at alerts of the
	// current stage, indexed like its alerts.
	AlertETAs []*time.Time `json:"alertEtas,omitempty"`
	// Forecast is the expected temperature curve to the finish as
	// [unix milliseconds, temp] pairs.
	Forecast [][2]float64 `json:"forecast"`
	// Finish is the actual or expected finish.
	Finish *time.Time `json:"finish,omitempty"`
}

// StagePlan is the actual or expected timing of a stage.
type StagePlan struct {
	Start *time.Time `json:"start,omitempty"`
	End   *time.Time `json:"end,omitempty"`
}

func ptr[T any](v T) *T { return &v }

// view computes the view of the session at now.
func (s *Session) view(now time.Time, pts []Point) *View {
	v := &View{Session: s, NeedsAck: s.NeedsAck(), Plan: make([]StagePlan, len(s.Stages)), Forecast: [][2]float64{}}

	ep := toEstimate(pts)
	if slope, ok := estimate.Slope(ep, time.Minute); ok && s.Active() {
		v.Trend = ptr(slope * 60)
	}

	for i, st := range s.Stages {
		if !st.Started.IsZero() {
			v.Plan[i].Start = ptr(st.Started)
		}

		if !st.Ended.IsZero() {
			v.Plan[i].End = ptr(st.Ended)
		}
	}

	if !s.Active() {
		if !s.Ended.IsZero() && s.Status == Finished {
			v.Finish = ptr(s.Ended)
		}

		return v
	}

	if s.Temp == nil {
		return v
	}

	f := forecaster{s: s, view: v, t: now, temp: *s.Temp, pts: ep}
	f.add()

	first := s.Stage
	if s.Status == Waiting {
		first++
	}

	for i := first; i < len(s.Profile.Stages); i++ {
		if !f.stage(i, i == s.Stage && s.Status == Running) {
			return v
		}
	}

	v.Finish = ptr(f.t)

	return v
}

func toEstimate(pts []Point) []estimate.Point {
	ep := make([]estimate.Point, len(pts))
	for i, p := range pts {
		ep[i] = estimate.Point{Time: p.Time, Temp: p.Temp}
	}

	return ep
}

// forecaster walks the remaining stages and builds the forecast.
type forecaster struct {
	s    *Session
	view *View
	t    time.Time
	temp float64
	pts  []estimate.Point
}

func (f *forecaster) add() {
	f.view.Forecast = append(f.view.Forecast, [2]float64{float64(f.t.UnixMilli()), math.Round(f.temp*100) / 100})
}

// stage forecasts the stage i. It returns false when it cannot be
// estimated.
func (f *forecaster) stage(i int, current bool) bool {
	stage, st := &f.s.Profile.Stages[i], &f.s.Stages[i]

	if !current {
		f.view.Plan[i].Start = ptr(f.t)
	}

	switch stage.Type {
	case profile.Reach:
		if !f.reach(stage, current) {
			return false
		}
	case profile.Hold:
		left := time.Duration(stage.Duration)
		if current {
			left -= time.Duration(st.Elapsed * float64(time.Second))
		}

		f.temp = math.Min(math.Max(f.temp, *stage.Min), *stage.Max)
		f.add()
		f.t = f.t.Add(max(left, 0))
		f.add()
	case profile.Timer:
		left := time.Duration(stage.Duration)
		if current {
			left -= time.Duration(st.Elapsed * float64(time.Second))
		}

		f.t = f.t.Add(max(left, 0))
		f.add()
	}

	f.view.Plan[i].End = ptr(f.t)

	return true
}

func (f *forecaster) reach(stage *profile.Stage, current bool) bool {
	target := *stage.Target

	if target > f.temp {
		rate := f.s.HeatRate
		if current {
			if r, ok := estimate.Slope(f.pts, 3*time.Minute); ok && r > 0.1/60 {
				rate = r
			}
		}

		if rate <= 0 {
			rate = estimate.DefaultHeatRate
		}

		start, t0 := f.t, f.temp
		d := time.Duration((target - f.temp) / rate * float64(time.Second))

		if current {
			f.alertETAs(stage, func(at float64) (time.Duration, bool) {
				if at <= t0 || at > target {
					return 0, false
				}

				return time.Duration((at - t0) / rate * float64(time.Second)), true
			}, start)
		}

		f.t, f.temp = f.t.Add(d), target
		f.add()

		return true
	}

	c := f.s.Cooling

	total, ok := c.Time(f.temp, target)
	if !ok {
		return false
	}

	start, t0 := f.t, f.temp

	if current {
		f.alertETAs(stage, func(at float64) (time.Duration, bool) {
			if at >= t0 || at < target {
				return 0, false
			}

			return c.Time(t0, at)
		}, start)
	}

	const steps = 24
	for j := 1; j <= steps; j++ {
		d := total * time.Duration(j) / steps
		f.t, f.temp = start.Add(d), c.Temp(t0, d)
		f.add()
	}

	f.temp = target

	return true
}

func (f *forecaster) alertETAs(stage *profile.Stage, eta func(float64) (time.Duration, bool), start time.Time) {
	f.view.AlertETAs = make([]*time.Time, len(stage.Alerts))

	for i, a := range stage.Alerts {
		if a.At == nil || f.s.Stages[f.s.Stage].Alerts[i].Done {
			continue
		}

		if d, ok := eta(*a.At); ok {
			f.view.AlertETAs[i] = ptr(start.Add(d))
		}
	}
}
