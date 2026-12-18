// Package api implements the HTTP API: the v1 endpoints kept for backward
// compatibility and the v2 endpoints.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/profile"
	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/session"
	"github.com/jtyr/tempreader/v2/internal/version"
)

// SensorReader provides access to the sensors.
type SensorReader interface {
	List() ([]string, error)
	Read(ctx context.Context, id string) (sensor.Reading, error)
	Info(id string) (sensor.Info, error)
}

// Profiles provides the profiles.
type Profiles interface {
	List() ([]profile.Entry, error)
	Get(id string) (*profile.Profile, error)
}

// Sessions runs the sessions.
type Sessions interface {
	Start(req session.StartRequest) (*session.View, error)
	Stop() (*session.View, error)
	Advance() (*session.View, error)
	Ack() (*session.View, error)
	View() *session.View
	History() ([]session.Point, error)
}

// Options are the optional parts of the API. The endpoints of the missing
// parts are not registered.
type Options struct {
	Profiles Profiles
	Sessions Sessions
	Bus      *events.Bus
	// Web serves the web app at /.
	Web http.Handler
}

// API holds the HTTP handlers.
type API struct {
	sensors SensorReader
	opts    Options
	log     *slog.Logger
}

// New returns the HTTP handler with all routes registered.
func New(sensors SensorReader, opts Options, log *slog.Logger) http.Handler {
	a := &API{sensors: sensors, opts: opts, log: log}
	mux := http.NewServeMux()

	// v1 (backward compatible, including the optional trailing slash).
	const v1 = "/tempreader/api/v1.0/sensors"
	mux.HandleFunc("GET "+v1, a.v1List)
	mux.HandleFunc("GET "+v1+"/{$}", a.v1List)
	mux.HandleFunc("GET "+v1+"/{id}", a.v1Sensor)
	mux.HandleFunc("GET "+v1+"/{id}/{$}", a.v1Sensor)

	// v2.
	mux.HandleFunc("GET /api/v2/info", a.info)
	mux.HandleFunc("GET /api/v2/sensors", a.v2List)
	mux.HandleFunc("GET /api/v2/sensors/{id}", a.v2Sensor)

	if opts.Profiles != nil {
		mux.HandleFunc("GET /api/v2/profiles", a.profiles)
		mux.HandleFunc("GET /api/v2/profiles/{id}", a.profile)
	}

	if opts.Sessions != nil {
		mux.HandleFunc("GET /api/v2/session", a.session)
		mux.HandleFunc("POST /api/v2/session", a.start)
		mux.HandleFunc("DELETE /api/v2/session", a.command(opts.Sessions.Stop))
		mux.HandleFunc("POST /api/v2/session/ack", a.command(opts.Sessions.Ack))
		mux.HandleFunc("POST /api/v2/session/advance", a.command(opts.Sessions.Advance))
		mux.HandleFunc("GET /api/v2/session/history", a.history)
	}

	if opts.Bus != nil {
		mux.HandleFunc("GET /api/v2/events", a.events)
	}

	if opts.Web != nil {
		mux.Handle("GET /", opts.Web)
	}

	return a.logRequests(cors(mux))
}

// cors allows the action buttons of the ntfy web app (and other pages on
// the trusted LAN) to call the API.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (a *API) profiles(w http.ResponseWriter, _ *http.Request) {
	list, err := a.opts.Profiles.List()
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Profiles []profile.Entry `json:"profiles"`
	}{list})
}

func (a *API) profile(w http.ResponseWriter, r *http.Request) {
	p, err := a.opts.Profiles.Get(r.PathValue("id"))
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusOK, p)
}

func (a *API) session(w http.ResponseWriter, _ *http.Request) {
	v := a.opts.Sessions.View()
	if v == nil {
		a.error(w, session.ErrNoSession)
		return
	}

	writeJSON(w, http.StatusOK, v)
}

func (a *API) start(w http.ResponseWriter, r *http.Request) {
	var req session.StartRequest

	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil {
		a.error(w, fmt.Errorf("%w: %w", errInvalidBody, err))
		return
	}

	v, err := a.opts.Sessions.Start(req)
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, v)
}

func (a *API) command(fn func() (*session.View, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		v, err := fn()
		if err != nil {
			a.error(w, err)
			return
		}

		writeJSON(w, http.StatusOK, v)
	}
}

func (a *API) history(w http.ResponseWriter, _ *http.Request) {
	pts, err := a.opts.Sessions.History()
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Points []session.Point `json:"points"`
	}{pts})
}

// events streams the bus as Server-Sent Events. The current session state
// is sent first.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	ch, cancel := a.opts.Bus.Subscribe(32)

	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(typ string, data any) bool {
		b, err := json.Marshal(data)
		if err != nil {
			return false
		}

		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ, b); err != nil {
			return false
		}

		return rc.Flush() == nil
	}

	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return
	}

	if a.opts.Sessions != nil && !send(events.TypeState, a.opts.Sessions.View()) {
		return
	}

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case e, ok := <-ch:
			if !ok {
				return
			}

			data := e.Data
			if n, ok := data.(session.Note); ok {
				data = n.LogEntry
			}

			if !send(e.Type, data) {
				return
			}
		}
	}
}

type v1SensorList struct {
	Sensors []string `json:"sensors"`
}

type v1SensorInfo struct {
	Crc  bool    `json:"crc"`
	Temp float64 `json:"temp"`
}

func (a *API) v1List(w http.ResponseWriter, _ *http.Request) {
	ids, err := a.sensors.List()
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusOK, v1SensorList{Sensors: ids})
}

func (a *API) v1Sensor(w http.ResponseWriter, r *http.Request) {
	rd, err := a.sensors.Read(r.Context(), r.PathValue("id"))
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusOK, v1SensorInfo{Crc: true, Temp: rd.Temp})
}

type info struct {
	Version string `json:"version"`
}

func (a *API) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, info{Version: version.Version})
}

type sensorStatus struct {
	ID string `json:"id"`
	*sensor.Info
	Temp  *float64   `json:"temp,omitempty"`
	Time  *time.Time `json:"time,omitempty"`
	Error string     `json:"error,omitempty"`
}

type sensorList struct {
	Sensors []sensorStatus `json:"sensors"`
}

func (a *API) v2List(w http.ResponseWriter, r *http.Request) {
	ids, err := a.sensors.List()
	if err != nil {
		a.error(w, err)
		return
	}

	list := sensorList{Sensors: make([]sensorStatus, 0, len(ids))}

	for _, id := range ids {
		s := sensorStatus{ID: id}

		if info, err := a.sensors.Info(id); err == nil {
			s.Info = &info
		}

		rd, err := a.sensors.Read(r.Context(), id)
		if err != nil {
			s.Error = err.Error()
		} else {
			s.Temp, s.Time = &rd.Temp, &rd.Time
		}

		list.Sensors = append(list.Sensors, s)
	}

	writeJSON(w, http.StatusOK, list)
}

func (a *API) v2Sensor(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	rd, err := a.sensors.Read(r.Context(), id)
	if err != nil {
		a.error(w, err)
		return
	}

	s := sensorStatus{ID: id, Temp: &rd.Temp, Time: &rd.Time}

	if info, err := a.sensors.Info(id); err == nil {
		s.Info = &info
	}

	writeJSON(w, http.StatusOK, s)
}

var errInvalidBody = errors.New("invalid request body")

type errorBody struct {
	Error string `json:"error"`
}

// error maps the sensor errors to HTTP status codes.
func (a *API) error(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable

	switch {
	case errors.Is(err, sensor.ErrInvalidID), errors.Is(err, session.ErrBadRequest), errors.Is(err, errInvalidBody):
		status = http.StatusBadRequest
	case errors.Is(err, sensor.ErrNotFound), errors.Is(err, profile.ErrNotFound), errors.Is(err, session.ErrNoSession):
		status = http.StatusNotFound
	case errors.Is(err, session.ErrActive), errors.Is(err, session.ErrNotActive):
		status = http.StatusConflict
	case errors.Is(err, profile.ErrInvalid):
		status = http.StatusUnprocessableEntity
	}

	a.log.Warn("request failed", "error", err, "status", status)
	writeJSON(w, status, errorBody{Error: err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the Flusher of the original
// writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (a *API) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		a.log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"remote", r.RemoteAddr, "duration", time.Since(start))
	})
}
