package session

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sensor"
)

type fakeSensors struct {
	mu sync.Mutex
	r  sensor.Reading
}

func (f *fakeSensors) List() ([]string, error) { return []string{"28-000000000001"}, nil }

func (f *fakeSensors) Latest(string) (sensor.Reading, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.r, !f.r.Time.IsZero()
}

func (f *fakeSensors) set(now time.Time, v float64) {
	f.mu.Lock()
	f.r = sensor.Reading{ID: "28-000000000001", Temp: v, Time: now}
	f.mu.Unlock()
}

type fakeProfiles map[string]string

func (f fakeProfiles) Get(id string) (*profile.Profile, error) {
	y, ok := f[id]
	if !ok {
		return nil, profile.ErrNotFound
	}

	return profile.Parse(id, []byte(y))
}

func newManager(t *testing.T, dir string, sensors *fakeSensors, clock *time.Time) *Manager {
	t.Helper()

	m := NewManager(Config{StateDir: dir, Ambient: 21}, sensors, fakeProfiles{"yoghurt": yoghurt}, events.New(),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.now = func() time.Time { return *clock }

	if err := m.Load(); err != nil {
		t.Fatal(err)
	}

	return m
}

func TestManagerResume(t *testing.T) {
	dir := t.TempDir()
	now := t0
	sensors := &fakeSensors{}
	sensors.set(now, 20)

	m := newManager(t, dir, sensors, &now)

	if _, err := m.Start(StartRequest{}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("empty request: error = %v", err)
	}

	if _, err := m.Start(StartRequest{Profile: "nope"}); !errors.Is(err, profile.ErrNotFound) {
		t.Errorf("unknown profile: error = %v", err)
	}

	if _, err := m.Start(StartRequest{Profile: "yoghurt"}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Start(StartRequest{Profile: "yoghurt"}); !errors.Is(err, ErrActive) {
		t.Errorf("second start: error = %v", err)
	}

	// Heat up to the hold in 10 minutes.
	for i := 1; i <= 600; i++ {
		now = now.Add(time.Second)
		sensors.set(now, 20+float64(i)*0.11)
		m.Tick()
	}

	v := m.View()
	if v.Stage != 1 || v.Trend == nil || *v.Trend < 6.4 || *v.Trend > 6.8 {
		t.Fatalf("stage = %d, trend = %v", v.Stage, v.Trend)
	}

	if v.Finish == nil || v.Plan[2].End == nil {
		t.Errorf("no expected finish: %+v", v.Plan)
	}

	pts, _ := m.History()
	if len(pts) < 110 {
		t.Errorf("history has %d points", len(pts))
	}

	// A restart: the new manager resumes the session and its history.
	m.closeHistory()
	now = now.Add(time.Minute)
	sensors.set(now, 83)

	m2 := newManager(t, dir, sensors, &now)

	pts2, _ := m2.History()
	if v := m2.View(); v == nil || v.Stage != 1 || v.Status != Running || len(pts2) != len(pts) {
		t.Fatalf("resumed: %+v, %d points", v, len(pts2))
	}

	m2.Tick()

	if _, err := m2.Stop(); err != nil {
		t.Fatal(err)
	}

	if _, err := m2.Ack(); !errors.Is(err, ErrNotActive) {
		t.Errorf("ack after stop: error = %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil || !strings.Contains(string(data), `"status":"stopped"`) {
		t.Errorf("saved state: %s, %v", data, err)
	}

	// A new session replaces the stopped one.
	if v, err := m2.Start(StartRequest{Threshold: new(40.0)}); err != nil || v.Profile.Name != "Threshold 40 °C" {
		t.Errorf("threshold session: %v", err)
	}
}
