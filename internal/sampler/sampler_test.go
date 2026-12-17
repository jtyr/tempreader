package sampler_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/events"
	"github.com/jtyr/tempreader/v2/internal/sampler"
	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/sensortest"
)

func TestSampler(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, "28-0116213c40ee", 23187)
	sensortest.SetW1Slave(t, root, "28-000005e2fdc3", 24750, false)

	bus := events.New()
	ch, cancel := bus.Subscribe(4)

	defer cancel()

	r := sensor.New(root)
	s := sampler.New(r, time.Second, bus, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Poll(context.Background())

	if e := <-ch; e.Type != events.TypeReading || e.Data.(sensor.Reading).Temp != 23.187 {
		t.Errorf("event = %+v", e)
	}

	// The cached reading is served even after the file changed.
	sensortest.SetTemperature(t, root, "28-0116213c40ee", 30000)

	if rd, err := s.Read(context.Background(), "28-0116213c40ee"); err != nil || rd.Temp != 23.187 {
		t.Errorf("Read() = %v, %v", rd, err)
	}

	if _, err := s.Read(context.Background(), "28-000005e2fdc3"); !errors.Is(err, sensor.ErrCRC) {
		t.Errorf("Read(CRC error) error = %v", err)
	}

	if _, ok := s.Latest("28-000005e2fdc3"); ok {
		t.Error("Latest() of a failing sensor is ok")
	}

	if ids, _ := s.List(); len(ids) != 2 {
		t.Errorf("List() = %v", ids)
	}
}
