// Package sensor reads DS18B20 temperature sensors via the Linux 1-Wire sysfs
// interface (w1_therm kernel module).
package sensor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultRoot is the sysfs directory with the 1-Wire devices.
const DefaultRoot = "/sys/bus/w1/devices"

// powerOnReset is the value (in millidegrees Celsius) the DS18B20 reports
// when a conversion was not performed, e.g. after a power glitch.
const powerOnReset = 85000

var (
	// ErrInvalidID is returned for a malformed sensor ID.
	ErrInvalidID = errors.New("invalid sensor ID")
	// ErrNotFound is returned when the sensor does not exist.
	ErrNotFound = errors.New("sensor not found")
	// ErrCRC is returned when the sensor data failed the CRC check.
	ErrCRC = errors.New("sensor data failed the CRC check")
	// ErrPowerOnReset is returned when the sensor keeps reporting its
	// power-on reset value (85 °C) right after a very different reading.
	ErrPowerOnReset = errors.New("sensor reported its power-on reset value")
)

// idPattern matches the DS18B20 family (28) followed by a 48-bit serial.
var idPattern = regexp.MustCompile(`^28-[0-9a-f]{12}$`)

// Reading is one temperature measurement.
type Reading struct {
	ID   string    `json:"id"`
	Temp float64   `json:"temp"`
	Time time.Time `json:"time"`
}

// Reader reads sensors from a sysfs tree. The zero value is not usable, use
// New.
type Reader struct {
	// Root is the directory with the 1-Wire devices.
	Root string
	// Retries is how many times a suspicious power-on reset value is read
	// again before giving up.
	Retries int
	// RetryDelay is the delay between the retries. The DS18B20 needs up to
	// 750 ms for a 12-bit conversion.
	RetryDelay time.Duration
	// MaxJump is the temperature difference (°C) from the last good reading
	// above which the power-on reset value is considered invalid.
	MaxJump float64

	now  func() time.Time
	mu   sync.Mutex
	last map[string]float64
}

// New returns a Reader for the given sysfs root.
func New(root string) *Reader {
	return &Reader{
		Root:       root,
		Retries:    2,
		RetryDelay: 750 * time.Millisecond,
		MaxJump:    2,
		now:        time.Now,
		last:       map[string]float64{},
	}
}

// ValidID reports whether id is a well-formed DS18B20 sensor ID.
func ValidID(id string) bool {
	return idPattern.MatchString(id)
}

// List returns the sorted IDs of all DS18B20 sensors.
func (r *Reader) List() ([]string, error) {
	entries, err := os.ReadDir(r.Root)
	if err != nil {
		return nil, fmt.Errorf("listing sensors: %w", err)
	}

	ids := []string{}

	for _, e := range entries {
		if !ValidID(e.Name()) {
			continue
		}

		// The sysfs entries are symlinks, so stat the target.
		info, err := os.Stat(filepath.Join(r.Root, e.Name()))
		if err != nil || !info.IsDir() {
			continue
		}

		ids = append(ids, e.Name())
	}

	sort.Strings(ids)

	return ids, nil
}

// Read returns the current temperature of the sensor.
func (r *Reader) Read(ctx context.Context, id string) (Reading, error) {
	if !ValidID(id) {
		return Reading{}, ErrInvalidID
	}

	dir := filepath.Join(r.Root, id)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Reading{}, ErrNotFound
		}

		return Reading{}, err
	}

	for attempt := 0; ; attempt++ {
		milli, err := readMillidegrees(dir)
		if err != nil {
			return Reading{}, err
		}

		temp := float64(milli) / 1000

		if milli == powerOnReset && r.suspicious(id, temp) {
			if attempt < r.Retries {
				if err := sleep(ctx, r.RetryDelay); err != nil {
					return Reading{}, err
				}

				continue
			}

			if r.hasLast(id) {
				return Reading{}, ErrPowerOnReset
			}
		}

		r.mu.Lock()
		r.last[id] = temp
		r.mu.Unlock()

		return Reading{ID: id, Temp: temp, Time: r.now()}, nil
	}
}

// suspicious reports whether a power-on reset value should be read again:
// always when there is no previous reading, otherwise only after a jump.
func (r *Reader) suspicious(id string, temp float64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	last, ok := r.last[id]

	return !ok || math.Abs(temp-last) > r.MaxJump
}

func (r *Reader) hasLast(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	_, ok := r.last[id]

	return ok
}

// readMillidegrees reads the temperature attribute provided by current
// kernels and falls back to parsing w1_slave on older ones.
func readMillidegrees(dir string) (int, error) {
	data, err := os.ReadFile(filepath.Join(dir, "temperature")) //nolint:gosec // dir is built from a validated sensor ID
	if err == nil {
		v, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			return 0, fmt.Errorf("parsing temperature: %w", err)
		}

		return v, nil
	}

	if !errors.Is(err, fs.ErrNotExist) {
		// The kernel returns an I/O error when the CRC check fails.
		return 0, fmt.Errorf("%w: %w", ErrCRC, err)
	}

	data, err = os.ReadFile(filepath.Join(dir, "w1_slave")) //nolint:gosec // dir is built from a validated sensor ID
	if err != nil {
		return 0, fmt.Errorf("reading w1_slave: %w", err)
	}

	return parseW1Slave(data)
}

// parseW1Slave parses the legacy w1_slave format:
//
//	73 01 4b 46 7f ff 0c 10 85 : crc=85 YES
//	73 01 4b 46 7f ff 0c 10 85 t=23187
func parseW1Slave(data []byte) (int, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))

	var lines []string
	for sc.Scan() {
		lines = append(lines, strings.TrimSpace(sc.Text()))
	}

	if len(lines) < 2 {
		return 0, errors.New("parsing w1_slave: unexpected format")
	}

	if !strings.HasSuffix(lines[0], "YES") {
		return 0, ErrCRC
	}

	_, t, ok := strings.Cut(lines[1], "t=")
	if !ok {
		return 0, errors.New("parsing w1_slave: missing temperature")
	}

	v, err := strconv.Atoi(t)
	if err != nil {
		return 0, fmt.Errorf("parsing w1_slave: %w", err)
	}

	return v, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
