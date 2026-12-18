// Package sampler reads all sensors periodically in a single goroutine and
// keeps the latest readings, so the HTTP requests never wait for the slow
// 1-Wire bus.
package sampler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/sensor"
)

// Reader provides access to the sensors.
type Reader interface {
	List() ([]string, error)
	Read(ctx context.Context, id string) (sensor.Reading, error)
	Info(id string) (sensor.Info, error)
}

type latest struct {
	reading sensor.Reading
	err     error
	at      time.Time
}

// Sampler polls the sensors.
type Sampler struct {
	reader   Reader
	interval time.Duration
	bus      *events.Bus
	log      *slog.Logger
	now      func() time.Time

	mu     sync.RWMutex
	ids    []string
	listed time.Time
	latest map[string]latest
}

// New returns a sampler reading the sensors every interval. The readings
// are published on the bus if it is not nil.
func New(reader Reader, interval time.Duration, bus *events.Bus, log *slog.Logger) *Sampler {
	return &Sampler{
		reader:   reader,
		interval: interval,
		bus:      bus,
		log:      log,
		now:      time.Now,
		latest:   map[string]latest{},
	}
}

// Run polls the sensors until the context is cancelled.
func (s *Sampler) Run(ctx context.Context) {
	t := time.NewTicker(s.interval)
	defer t.Stop()

	for {
		s.Poll(ctx)

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Poll reads all sensors once. The list of sensors is refreshed every 30
// seconds.
func (s *Sampler) Poll(ctx context.Context) {
	s.mu.RLock()
	ids, fresh := s.ids, s.now().Sub(s.listed) < 30*time.Second
	s.mu.RUnlock()

	if !fresh {
		list, err := s.reader.List()
		if err != nil {
			s.log.Warn("cannot list sensors", "error", err)
		} else {
			ids = list

			s.mu.Lock()
			s.ids, s.listed = list, s.now()
			s.mu.Unlock()
		}
	}

	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}

		r, err := s.reader.Read(ctx, id)

		s.mu.Lock()
		prev := s.latest[id]
		s.latest[id] = latest{reading: r, err: err, at: s.now()}
		s.mu.Unlock()

		if err != nil {
			if prev.err == nil {
				s.log.Warn("cannot read sensor", "id", id, "error", err)
			}

			continue
		}

		if s.bus != nil {
			s.bus.Publish(events.Event{Type: events.TypeReading, Data: r})
		}
	}
}

// List returns the sensors found by the last poll.
func (s *Sampler) List() ([]string, error) {
	s.mu.RLock()
	ids, listed := s.ids, !s.listed.IsZero()
	s.mu.RUnlock()

	if !listed {
		return s.reader.List()
	}

	return append([]string(nil), ids...), nil
}

// Read returns the latest reading of the sensor if it is recent, otherwise
// it reads the sensor directly.
func (s *Sampler) Read(ctx context.Context, id string) (sensor.Reading, error) {
	s.mu.RLock()
	l, ok := s.latest[id]
	s.mu.RUnlock()

	if ok && s.now().Sub(l.at) <= 3*s.interval+time.Second {
		return l.reading, l.err
	}

	return s.reader.Read(ctx, id)
}

// Info returns the description of the sensor.
func (s *Sampler) Info(id string) (sensor.Info, error) {
	return s.reader.Info(id)
}

// Latest returns the latest successful reading of the sensor, if any.
func (s *Sampler) Latest(id string) (sensor.Reading, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	l, ok := s.latest[id]
	if !ok || l.err != nil {
		return sensor.Reading{}, false
	}

	return l.reading, true
}
