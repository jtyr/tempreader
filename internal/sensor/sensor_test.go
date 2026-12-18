package sensor_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/sensor"
	"github.com/jtyr/tempreader/v2/internal/sensortest"
)

const (
	id1 = "28-0116213c40ee"
	id2 = "28-000005e2fdc3"
)

func newReader(root string) *sensor.Reader {
	r := sensor.New(root)
	r.RetryDelay = time.Millisecond

	return r
}

func TestList(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, id1, 23187)
	sensortest.SetW1Slave(t, root, id2, 24750, true)

	// Entries that must be ignored.
	if err := os.MkdirAll(filepath.Join(root, "w1_bus_master1"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "28-ffffffffffff"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ids, err := newReader(root).List()
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{id2, id1}; !slices.Equal(ids, want) {
		t.Errorf("List() = %v, want %v", ids, want)
	}
}

func TestListMissingRoot(t *testing.T) {
	if _, err := newReader(filepath.Join(t.TempDir(), "missing")).List(); err == nil {
		t.Error("List() expected an error")
	}
}

func TestRead(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, id1, 23187)
	sensortest.SetW1Slave(t, root, id2, -1250, true)

	tests := []struct {
		id   string
		want float64
	}{
		{id1, 23.187},
		{id2, -1.25},
	}

	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			rd, err := newReader(root).Read(context.Background(), tt.id)
			if err != nil {
				t.Fatal(err)
			}

			if rd.Temp != tt.want || rd.ID != tt.id || rd.Time.IsZero() {
				t.Errorf("Read() = %+v, want temp %v", rd, tt.want)
			}
		})
	}
}

func TestReadErrors(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetW1Slave(t, root, id2, 24750, false)

	tests := []struct {
		name string
		id   string
		want error
	}{
		{"invalid", "../etc", sensor.ErrInvalidID},
		{"missing", id1, sensor.ErrNotFound},
		{"crc", id2, sensor.ErrCRC},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newReader(root).Read(context.Background(), tt.id)
			if !errors.Is(err, tt.want) {
				t.Errorf("Read() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestReadPowerOnReset(t *testing.T) {
	root := sensortest.Dir(t)
	r := newReader(root)

	// Without a previous reading, 85 °C is accepted after the retries.
	sensortest.SetTemperature(t, root, id1, 85000)

	rd, err := r.Read(context.Background(), id1)
	if err != nil || rd.Temp != 85 {
		t.Fatalf("Read() = %v, %v, want 85", rd.Temp, err)
	}

	// Close to the previous reading, 85 °C is a real value.
	sensortest.SetTemperature(t, root, id1, 84500)

	if _, err := r.Read(context.Background(), id1); err != nil {
		t.Fatal(err)
	}

	sensortest.SetTemperature(t, root, id1, 85000)

	if _, err := r.Read(context.Background(), id1); err != nil {
		t.Errorf("Read() error = %v, want nil", err)
	}

	// A jump to 85 °C is rejected.
	sensortest.SetTemperature(t, root, id1, 45000)

	if _, err := r.Read(context.Background(), id1); err != nil {
		t.Fatal(err)
	}

	sensortest.SetTemperature(t, root, id1, 85000)

	if _, err := r.Read(context.Background(), id1); !errors.Is(err, sensor.ErrPowerOnReset) {
		t.Errorf("Read() error = %v, want %v", err, sensor.ErrPowerOnReset)
	}
}

func TestReadContextCancelled(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, id1, 85000)

	r := sensor.New(root)
	r.RetryDelay = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := r.Read(ctx, id1); !errors.Is(err, context.Canceled) {
		t.Errorf("Read() error = %v, want %v", err, context.Canceled)
	}
}

func TestInfo(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetTemperature(t, root, id1, 23187)
	sensortest.SetAttr(t, root, id1, "resolution", "12")
	sensortest.SetAttr(t, root, id1, "ext_power", "1")
	sensortest.SetW1Slave(t, root, id2, 24750, true)
	sensortest.SetAttr(t, root, id2, "resolution", "9")
	sensortest.SetAttr(t, root, id2, "ext_power", "0")

	r := newReader(root)

	tests := []struct {
		id   string
		want sensor.Info
	}{
		{id1, sensor.Info{Type: "DS18B20", Interface: "1-Wire", Range: [2]float64{-55, 125}, Accuracy: 0.5, Resolution: 0.0625, Power: "external"}},
		{id2, sensor.Info{Type: "DS18B20", Interface: "1-Wire", Range: [2]float64{-55, 125}, Accuracy: 0.5, Resolution: 0.5, Power: "parasitic"}},
	}

	for _, tt := range tests {
		got, err := r.Info(tt.id)
		if err != nil {
			t.Fatalf("Info(%s): %v", tt.id, err)
		}

		if got != tt.want {
			t.Errorf("Info(%s) = %+v, want %+v", tt.id, got, tt.want)
		}
	}

	// The result is cached: the driver is not asked again.
	sensortest.SetAttr(t, root, id1, "resolution", "10")

	if got, _ := r.Info(id1); got.Resolution != 0.0625 {
		t.Errorf("cached resolution = %v, want 0.0625", got.Resolution)
	}
}

func TestInfoWithoutAttributes(t *testing.T) {
	root := sensortest.Dir(t)
	sensortest.SetW1Slave(t, root, id1, 24750, true)

	got, err := newReader(root).Info(id1)
	if err != nil {
		t.Fatal(err)
	}

	if got.Type != "DS18B20" || got.Resolution != 0 || got.Power != "" {
		t.Errorf("Info = %+v, want the type without the configuration", got)
	}
}

func TestInfoErrors(t *testing.T) {
	r := newReader(sensortest.Dir(t))

	if _, err := r.Info("nonsense"); !errors.Is(err, sensor.ErrInvalidID) {
		t.Errorf("invalid ID: err = %v, want ErrInvalidID", err)
	}

	if _, err := r.Info(id1); !errors.Is(err, sensor.ErrNotFound) {
		t.Errorf("missing sensor: err = %v, want ErrNotFound", err)
	}
}
