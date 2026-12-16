// Package api implements the HTTP API: the v1 endpoints kept for backward
// compatibility and the v2 endpoints.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/version"
)

// SensorReader provides access to the sensors.
type SensorReader interface {
	List() ([]string, error)
	Read(ctx context.Context, id string) (sensor.Reading, error)
}

// API holds the HTTP handlers.
type API struct {
	sensors SensorReader
	log     *slog.Logger
}

// New returns the HTTP handler with all routes registered.
func New(sensors SensorReader, log *slog.Logger) http.Handler {
	a := &API{sensors: sensors, log: log}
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

	return a.logRequests(mux)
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
	ID    string     `json:"id"`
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
	rd, err := a.sensors.Read(r.Context(), r.PathValue("id"))
	if err != nil {
		a.error(w, err)
		return
	}

	writeJSON(w, http.StatusOK, rd)
}

type errorBody struct {
	Error string `json:"error"`
}

// error maps the sensor errors to HTTP status codes.
func (a *API) error(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable

	switch {
	case errors.Is(err, sensor.ErrInvalidID):
		status = http.StatusBadRequest
	case errors.Is(err, sensor.ErrNotFound):
		status = http.StatusNotFound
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

func (a *API) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		a.log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"remote", r.RemoteAddr, "duration", time.Since(start))
	})
}
