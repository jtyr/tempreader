package session

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jtyr/tempreader/v2/internal/estimate"
	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sensor"
)

var (
	// ErrNoSession is returned when there is no session.
	ErrNoSession = errors.New("no session")
	// ErrNotActive is returned when the session is not running.
	ErrNotActive = errors.New("the session is not running")
	// ErrActive is returned when starting a session while one is running.
	ErrActive = errors.New("a session is already running")
	// ErrNoSensor is returned when there is no sensor for the session.
	ErrNoSensor = errors.New("no sensor available")
	// ErrBadRequest is returned for an invalid start request.
	ErrBadRequest = errors.New("either a profile or a threshold is required")
)

const (
	// pointInterval is the resolution of the session history.
	pointInterval = 5 * time.Second
	// fitWindow is how much of the cooling curve is used for the fit.
	fitWindow = 15 * time.Minute
	// saveInterval is how often the state is saved without a change.
	saveInterval = 30 * time.Second
	// keepHistory is how many session history files are kept.
	keepHistory = 30
)

// Sensors provides the latest readings.
type Sensors interface {
	List() ([]string, error)
	Latest(id string) (sensor.Reading, bool)
}

// Profiles provides the profiles.
type Profiles interface {
	Get(id string) (*profile.Profile, error)
}

// Config configures the manager.
type Config struct {
	// StateDir is the directory for the session state and history.
	StateDir string
	// Sensor is the sensor used by the sessions (the first one if empty).
	Sensor string
	// Ambient is the configured ambient temperature for the cooling
	// estimates.
	Ambient float64
}

// Note is a log entry published on the bus, with the title for the
// notification.
type Note struct {
	LogEntry

	Title string
	// Active tells whether the session is still running.
	Active bool
}

// Manager runs the session.
type Manager struct {
	cfg      Config
	sensors  Sensors
	profiles Profiles
	bus      *events.Bus
	log      *slog.Logger
	now      func() time.Time

	mu        sync.Mutex
	s         *Session
	points    []Point
	history   *os.File
	lastSave  time.Time
	lastPoint time.Time
}

// NewManager returns a manager. Call Load before Run.
func NewManager(cfg Config, sensors Sensors, profiles Profiles, bus *events.Bus, log *slog.Logger) *Manager {
	return &Manager{cfg: cfg, sensors: sensors, profiles: profiles, bus: bus, log: log, now: time.Now}
}

func (m *Manager) statePath() string { return filepath.Join(m.cfg.StateDir, "session.json") }

func (m *Manager) historyPath(id string) string {
	return filepath.Join(m.cfg.StateDir, "sessions", id+".csv")
}

// Load resumes the saved session, if any.
func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := os.ReadFile(m.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}

	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("cannot parse %s: %w", m.statePath(), err)
	}

	if s.Profile == nil || len(s.Stages) != len(s.Profile.Stages) || s.Stage >= len(s.Stages) {
		return fmt.Errorf("invalid session in %s", m.statePath())
	}

	m.s = &s
	m.points = m.readHistory(s.ID)

	if len(m.points) > 0 {
		m.lastPoint = m.points[len(m.points)-1].Time
	}

	if s.Active() {
		if err := m.openHistory(); err != nil {
			return err
		}

		m.log.Info("resumed session", "id", s.ID, "profile", s.Profile.Name, "stage", s.Profile.Stages[s.Stage].Name)
	}

	return nil
}

func (m *Manager) readHistory(id string) []Point {
	f, err := os.Open(m.historyPath(id))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	r := csv.NewReader(bufio.NewReader(f))
	r.FieldsPerRecord = 3

	var pts []Point

	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			continue
		}

		t, err1 := time.Parse(time.RFC3339, rec[0])
		v, err2 := strconv.ParseFloat(rec[1], 64)
		st, err3 := strconv.Atoi(rec[2])

		if err1 == nil && err2 == nil && err3 == nil {
			pts = append(pts, Point{Time: t, Temp: v, Stage: st})
		}
	}

	return pts
}

func (m *Manager) openHistory() error {
	if err := os.MkdirAll(filepath.Dir(m.historyPath(m.s.ID)), 0o750); err != nil {
		return err
	}

	f, err := os.OpenFile(m.historyPath(m.s.ID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	m.history = f

	return nil
}

func (m *Manager) closeHistory() {
	if m.history != nil {
		_ = m.history.Close()
		m.history = nil
	}
}

// pruneHistory removes the oldest history files.
func (m *Manager) pruneHistory() {
	files, err := filepath.Glob(filepath.Join(m.cfg.StateDir, "sessions", "*.csv"))
	if err != nil || len(files) <= keepHistory {
		return
	}

	slices.Sort(files)

	for _, f := range files[:len(files)-keepHistory] {
		_ = os.Remove(f)
	}
}

// save writes the session state atomically.
func (m *Manager) save() {
	m.lastSave = m.now()

	data, err := json.Marshal(m.s)
	if err == nil {
		tmp := m.statePath() + ".tmp"
		if err = os.WriteFile(tmp, data, 0o600); err == nil {
			err = os.Rename(tmp, m.statePath())
		}
	}

	if err != nil {
		m.log.Error("cannot save the session", "error", err)
	}
}

// Run steps the session every second until the context is cancelled.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			if m.s != nil && m.s.Active() {
				m.save()
			}

			m.closeHistory()
			m.mu.Unlock()

			return
		case <-t.C:
			m.Tick()
		}
	}
}

// Tick steps the session once.
func (m *Manager) Tick() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.s == nil || !m.s.Active() {
		return
	}

	now := m.now()

	var r *sensor.Reading
	if rd, ok := m.sensors.Latest(m.s.Sensor); ok {
		r = &rd
	}

	stage, status := m.s.Stage, m.s.Status
	n := m.s.Step(now, r)

	if r != nil && now.Sub(r.Time) < freshness && r.Time.Sub(m.lastPoint) >= pointInterval {
		m.addPoint(Point{Time: r.Time, Temp: r.Temp, Stage: m.s.Stage})
	}

	m.publishLog(n)

	if n > 0 || stage != m.s.Stage || status != m.s.Status || now.Sub(m.lastSave) >= saveInterval {
		m.save()
	}

	if !m.s.Active() {
		m.closeHistory()
	}

	m.publishState()
}

func (m *Manager) addPoint(p Point) {
	m.points = append(m.points, p)
	m.lastPoint = p.Time

	if m.history != nil {
		line := p.Time.UTC().Format(time.RFC3339) + "," + ftoa(p.Temp) + "," + strconv.Itoa(p.Stage) + "\n"
		if _, err := m.history.WriteString(line); err != nil {
			m.log.Error("cannot write the history", "error", err)
		}
	}

	m.learn()
	m.bus.Publish(events.Event{Type: events.TypePoint, Data: p})
}

// learn updates the heating rate and the cooling model from the history of
// the current reach stage.
func (m *Manager) learn() {
	st, stage := &m.s.Stages[m.s.Stage], &m.s.Profile.Stages[m.s.Stage]
	if m.s.Status != Running || stage.Type != profile.Reach || st.Direction == 0 {
		return
	}

	from := st.Started
	if t := m.lastPoint.Add(-fitWindow); t.After(from) {
		from = t
	}

	i, _ := slices.BinarySearchFunc(m.points, from, func(p Point, t time.Time) int { return p.Time.Compare(t) })
	pts := toEstimate(m.points[i:])

	if st.Direction > 0 {
		if r, ok := estimate.Slope(pts, 3*time.Minute); ok && r > 0 {
			m.s.HeatRate = r
		}

		return
	}

	if c, ok := estimate.FitCooling(pts, m.cfg.Ambient); ok {
		m.s.Cooling = c
	}
}

func (m *Manager) publishLog(n int) {
	for _, e := range m.s.Log[len(m.s.Log)-n:] {
		title := m.s.Profile.Name
		if e.Kind != KindStart && e.Kind != KindDone && e.Kind != KindStop {
			title += " · " + m.s.Profile.Stages[e.Stage].Name
		}

		m.bus.Publish(events.Event{Type: events.TypeLog, Data: Note{LogEntry: e, Title: title, Active: m.s.Active()}})
	}
}

func (m *Manager) publishState() {
	m.bus.Publish(events.Event{Type: events.TypeState, Data: m.viewLocked()})
}

// StartRequest starts a session.
type StartRequest struct {
	Profile   string   `json:"profile,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
	Sensor    string   `json:"sensor,omitempty"`
}

// Start starts a new session. A finished or stopped session is replaced.
func (m *Manager) Start(req StartRequest) (*View, error) {
	var (
		p   *profile.Profile
		err error
	)

	switch {
	case req.Profile != "" && req.Threshold == nil:
		if p, err = m.profiles.Get(req.Profile); err != nil {
			return nil, err
		}
	case req.Profile == "" && req.Threshold != nil:
		if *req.Threshold < -55 || *req.Threshold > 125 {
			return nil, fmt.Errorf("%w: the threshold must be between -55 and 125 °C", ErrBadRequest)
		}

		p = profile.Threshold(*req.Threshold)
	default:
		return nil, ErrBadRequest
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.s != nil && m.s.Active() {
		return nil, ErrActive
	}

	id := req.Sensor
	if id == "" {
		id = m.cfg.Sensor
	}

	if id == "" {
		ids, err := m.sensors.List()
		if err != nil || len(ids) == 0 {
			return nil, ErrNoSensor
		}

		id = ids[0]
	}

	now := m.now()
	m.closeHistory()
	m.s = New(now.Format("20060102-150405"), p, id, m.cfg.Ambient, now)
	m.points, m.lastPoint = nil, time.Time{}

	if err := m.openHistory(); err != nil {
		m.log.Error("cannot open the history", "error", err)
	}

	m.pruneHistory()
	m.log.Info("started session", "id", m.s.ID, "profile", p.Name, "sensor", id)

	if rd, ok := m.sensors.Latest(id); ok {
		m.s.Step(now, &rd)

		if now.Sub(rd.Time) < freshness {
			m.addPoint(Point{Time: rd.Time, Temp: rd.Temp, Stage: m.s.Stage})
		}
	}

	m.publishLog(len(m.s.Log))
	m.save()
	m.publishState()

	return m.viewLocked(), nil
}

// command runs a command on the active session.
func (m *Manager) command(fn func(*Session, time.Time) error) (*View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.s == nil {
		return nil, ErrNoSession
	}

	n := len(m.s.Log)

	if err := fn(m.s, m.now()); err != nil {
		return nil, err
	}

	m.publishLog(len(m.s.Log) - n)
	m.save()

	if !m.s.Active() {
		m.closeHistory()
	}

	m.publishState()

	return m.viewLocked(), nil
}

// Stop stops the session.
func (m *Manager) Stop() (*View, error) {
	return m.command((*Session).Stop)
}

// Advance confirms a manual transition or skips the current stage.
func (m *Manager) Advance() (*View, error) {
	return m.command((*Session).Advance)
}

// Ack acknowledges the repeating alerts.
func (m *Manager) Ack() (*View, error) {
	return m.command(func(s *Session, now time.Time) error {
		_, err := s.Ack(now)
		return err
	})
}

// View returns the state of the session or nil when there is none.
func (m *Manager) View() *View {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.viewLocked()
}

func (m *Manager) viewLocked() *View {
	if m.s == nil {
		return nil
	}

	return m.s.clone().view(m.now(), m.points)
}

// History returns the points of the session history.
func (m *Manager) History() ([]Point, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.s == nil {
		return nil, ErrNoSession
	}

	return append([]Point{}, m.points...), nil
}

// clone returns a copy of the session that does not share the mutable
// slices.
func (s *Session) clone() *Session {
	c := *s
	c.Log = slices.Clone(s.Log)
	c.Stages = slices.Clone(s.Stages)

	for i := range c.Stages {
		c.Stages[i].Alerts = slices.Clone(s.Stages[i].Alerts)
	}

	if s.Temp != nil {
		c.Temp = ptr(*s.Temp)
	}

	return &c
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
