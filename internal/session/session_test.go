package session

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sensor"
)

const yoghurt = `
name: Yoghurt
stages:
  - name: Heat up
    type: reach
    target: 82
    alerts:
      - above: 87
        message: Too hot.
        priority: urgent
  - name: Hold
    type: hold
    min: 82
    max: 85
    duration: 30m
    hysteresis: 0.3
    alerts:
      - below: 82
        message: Too cold.
      - remaining: 5m
        message: 5 minutes left.
  - name: Cool down
    type: reach
    target: 45
    alerts:
      - at: 47
        message: Get the culture ready.
`

var t0 = time.Date(2026, 12, 17, 19, 30, 0, 0, time.UTC)

func mustProfile(t *testing.T, y string) *profile.Profile {
	t.Helper()

	p, err := profile.Parse("test", []byte(y))
	if err != nil {
		t.Fatal(err)
	}

	return p
}

func reading(now time.Time, v float64) *sensor.Reading {
	return &sensor.Reading{ID: "28-000000000001", Temp: v, Time: now}
}

// kinds returns the kinds and messages of the log entries.
func kinds(s *Session) []string {
	out := make([]string, len(s.Log))
	for i, e := range s.Log {
		out[i] = e.Kind + ": " + e.Message
	}

	return out
}

func TestYoghurtRun(t *testing.T) {
	s := New("1", mustProfile(t, yoghurt), "28-000000000001", 21, t0)

	const step = 5 * time.Second

	var (
		now     = t0
		v       = 20.0
		holdAt  time.Time
		coolAt  time.Time
		pts     []Point
		checked bool
	)

	// The milk cools down to a cold water bath at 15 °C, not to the
	// configured 21 °C.
	const bath, k = 15.0, 0.03 / 60

	for s.Active() && now.Before(t0.Add(5*time.Hour)) {
		now = now.Add(step)

		switch s.Stage {
		case 0:
			v += 1.5 * step.Minutes()
		case 1:
			if holdAt.IsZero() {
				holdAt = now
			}

			// A dip below the band 10 minutes into the hold.
			el := now.Sub(holdAt).Minutes()
			v = 83.5

			if el > 10 && el < 13 {
				v = 81.5
			}
		case 2:
			if coolAt.IsZero() {
				coolAt = now
			}

			v = bath + (83.5-bath)*math.Exp(-k*now.Sub(coolAt).Seconds())
		}

		s.Step(now, reading(now, v))
		pts = append(pts, Point{Time: now, Temp: v, Stage: s.Stage})

		// 15 minutes into the cooling, fit the model like the manager does
		// and check the expected finish.
		if s.Stage == 2 && !checked && !coolAt.IsZero() && now.Sub(coolAt) >= 15*time.Minute {
			checked = true
			m := &Manager{s: s, points: pts, cfg: Config{Ambient: 21}}
			m.lastPoint = now
			m.learn()

			if math.Abs(s.Cooling.Ambient-bath) > 2 {
				t.Errorf("fitted ambient = %.1f, want about %.0f", s.Cooling.Ambient, bath)
			}

			want := coolAt.Add(time.Duration(math.Log((83.5-bath)/(45-bath)) / k * float64(time.Second)))

			v := s.view(now, pts)
			if v.Finish == nil || v.Finish.Sub(want).Abs() > 3*time.Minute {
				t.Errorf("expected finish = %v, want about %v", v.Finish, want)
			}
		}
	}

	if !checked {
		t.Fatal("the cooling stage was not reached")
	}

	if s.Status != Finished {
		t.Fatalf("status = %s, want finished", s.Status)
	}

	want := []string{
		"start: Started Yoghurt. Heat up to 82 °C.",
		"stage: Heat up: reached 82 °C. Next: Hold 82–85 °C for 30 min.",
		"band: In the band at 83.5 °C, the 30 min timer started.",
		"alert: Too cold.",
		"return: Back in the band at 83.5 °C.",
		"info: 5 minutes left.",
		"stage: Hold: 30 min done. Next: Cool down to 45 °C.",
		"info: Get the culture ready.",
		"done: Cool down: reached 45 °C. Yoghurt finished.",
	}

	if got := kinds(s); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The hold continues to count while out of the band (onExit: continue).
	if d := s.Stages[1].Ended.Sub(s.Stages[1].Started); d < 30*time.Minute || d > 31*time.Minute {
		t.Errorf("hold took %v, want 30 min", d)
	}
}

func run(s *Session, from time.Time, d time.Duration, temp func(time.Duration) float64) time.Time {
	now := from

	for now.Sub(from) < d {
		now = now.Add(time.Second)
		s.Step(now, reading(now, temp(now.Sub(from))))
	}

	return now
}

func TestHoldOnExit(t *testing.T) {
	for _, tc := range []struct {
		onExit string
		want   time.Duration
	}{
		{profile.ExitContinue, 10 * time.Minute},
		{profile.ExitPause, 12 * time.Minute},
		{profile.ExitRestart, 15 * time.Minute},
	} {
		t.Run(tc.onExit, func(t *testing.T) {
			p := mustProfile(t, `
name: Hold
stages:
  - name: Hold
    type: hold
    min: 60
    max: 65
    duration: 10m
    onExit: `+tc.onExit+`
`)
			s := New("1", p, "x", 21, t0)

			// Out of the band between 3 and 5 minutes.
			run(s, t0, time.Hour, func(d time.Duration) float64 {
				if d > 3*time.Minute && d <= 5*time.Minute {
					return 50
				}

				return 62
			})

			if s.Status != Finished {
				t.Fatalf("status = %s", s.Status)
			}

			got := s.Stages[0].Ended.Sub(t0).Round(time.Minute)
			if got != tc.want {
				t.Errorf("hold took %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHoldWaitsForBand(t *testing.T) {
	p := mustProfile(t, `
name: Hold
stages:
  - name: Hold
    type: hold
    min: 60
    max: 65
    duration: 1m
`)
	s := New("1", p, "x", 21, t0)

	// Heating up from 40 °C: no too cold alert before the band is reached.
	run(s, t0, 5*time.Minute, func(d time.Duration) float64 { return math.Min(40+d.Minutes()*10, 62) })

	for _, e := range s.Log {
		if e.Kind == KindAlert || e.Kind == KindInfo {
			t.Errorf("unexpected alert %q", e.Message)
		}
	}

	if s.Status != Finished {
		t.Errorf("status = %s, want finished", s.Status)
	}
}

func TestRepeatAndAck(t *testing.T) {
	p := mustProfile(t, `
name: Repeat
stages:
  - name: Watch
    type: reach
    target: 10
    alerts:
      - above: 50
        repeat: 1m
`)
	s := New("1", p, "x", 21, t0)

	now := run(s, t0, 150*time.Second, func(time.Duration) float64 { return 55 })
	if n := countAlerts(s); n != 3 {
		t.Fatalf("alerts = %d, want 3 (at 0, 1 and 2 minutes)", n)
	}

	if !s.NeedsAck() {
		t.Error("needs ack = false")
	}

	if n, _ := s.Ack(now); n != 1 {
		t.Errorf("acknowledged %d alerts, want 1", n)
	}

	now = run(s, now, 5*time.Minute, func(time.Duration) float64 { return 55 })
	if n := countAlerts(s); n != 3 {
		t.Errorf("alerts after ack = %d, want 3", n)
	}

	// The alert fires again after the condition cleared.
	now = run(s, now, 10*time.Second, func(time.Duration) float64 { return 49 })
	run(s, now, 10*time.Second, func(time.Duration) float64 { return 55 })

	if n := countAlerts(s); n != 4 {
		t.Errorf("alerts after re-arm = %d, want 4", n)
	}
}

func countAlerts(s *Session) int {
	n := 0

	for _, e := range s.Log {
		if e.Kind == KindAlert || e.Kind == KindInfo {
			n++
		}
	}

	return n
}

func TestManualAdvanceAndTimer(t *testing.T) {
	p := mustProfile(t, `
name: Tea
stages:
  - name: Boil
    type: reach
    target: 95
    advance: manual
  - name: Steep
    type: timer
    duration: 3m
    alerts:
      - remaining: 30s
`)
	s := New("1", p, "x", 21, t0)

	now := run(s, t0, time.Minute, func(d time.Duration) float64 { return math.Min(90+d.Seconds(), 96) })
	if s.Status != Waiting {
		t.Fatalf("status = %s, want waiting", s.Status)
	}

	if e := s.Log[len(s.Log)-1]; !e.Advance || !e.Notify {
		t.Errorf("the wait entry = %+v, want a notification with the advance action", e)
	}

	// Nothing happens while waiting.
	now = run(s, now, time.Hour, func(time.Duration) float64 { return 96 })

	if err := s.Advance(now); err != nil {
		t.Fatal(err)
	}

	// The timer ignores the temperature, even a missing one.
	for i := 0; i < 200; i++ {
		now = now.Add(time.Second)
		s.Step(now, nil)
	}

	if s.Status != Finished {
		t.Fatalf("status = %s, want finished", s.Status)
	}

	got := kinds(s)
	for _, want := range []string{"info: 30 s left.", "sensor: No reading from the sensor for 31 s."} {
		if !strings.Contains(strings.Join(got, "\n"), want) {
			t.Errorf("log has no %q:\n%s", want, strings.Join(got, "\n"))
		}
	}
}

func TestStopAndSkip(t *testing.T) {
	s := New("1", mustProfile(t, yoghurt), "x", 21, t0)

	if err := s.Advance(t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	if s.Stage != 1 || s.Status != Running {
		t.Fatalf("stage = %d, status = %s", s.Stage, s.Status)
	}

	if err := s.Stop(t0.Add(2 * time.Minute)); err != nil {
		t.Fatal(err)
	}

	if err := s.Stop(t0.Add(3 * time.Minute)); err == nil {
		t.Error("stopping a stopped session succeeded")
	}

	if s.Status != Stopped || s.Stages[1].Ended.IsZero() {
		t.Errorf("status = %s, ended = %v", s.Status, s.Stages[1].Ended)
	}
}

func TestAtAlertFiresWhenAlreadyPast(t *testing.T) {
	s := New("1", mustProfile(t, yoghurt), "x", 21, t0)
	s.Stage = 2
	s.startStage(2, t0)

	run(s, t0, 5*time.Second, func(time.Duration) float64 { return 46 })

	if !strings.Contains(strings.Join(kinds(s), "\n"), "info: Get the culture ready.") {
		t.Errorf("log:\n%s", strings.Join(kinds(s), "\n"))
	}
}
