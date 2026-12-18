package estimate_test

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jtyr/tempreader/v2/internal/estimate"
)

var t0 = time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)

// cooling returns readings every 5 s of a liquid cooling from 84 °C to the
// ambient temperature, with noise and the 0.0625 °C resolution of the
// DS18B20.
func cooling(ambient, k float64, d time.Duration) []estimate.Point {
	rnd := rand.New(rand.NewPCG(1, 2))

	var pts []estimate.Point

	for t := time.Duration(0); t <= d; t += 5 * time.Second {
		v := ambient + (84-ambient)*math.Exp(-k*t.Seconds()) + rnd.NormFloat64()*0.05
		pts = append(pts, estimate.Point{Time: t0.Add(t), Temp: math.Round(v/0.0625) * 0.0625})
	}

	return pts
}

func TestFitCooling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ambient  float64
		k        float64
		data     time.Duration
		maxError time.Duration
	}{
		{"counter after 5 min", 21, 0.016 / 60, 5 * time.Minute, 6 * time.Minute},
		{"counter after 15 min", 21, 0.016 / 60, 15 * time.Minute, 3 * time.Minute},
		{"water bath after 5 min", 12, 0.05 / 60, 5 * time.Minute, 4 * time.Minute},
		{"water bath after 10 min", 12, 0.05 / 60, 10 * time.Minute, 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pts := cooling(tc.ambient, tc.k, tc.data)

			c, ok := estimate.FitCooling(pts, 21)
			if !ok {
				t.Fatal("no fit")
			}

			last := pts[len(pts)-1]
			got, ok := c.Time(last.Temp, 45)
			want := time.Duration(math.Log((84-tc.ambient)/(45-tc.ambient))/tc.k*float64(time.Second)) - tc.data

			if !ok || (got-want).Abs() > tc.maxError {
				t.Errorf("time to 45 °C = %v, want %v ± %v (ambient %.1f, k %.4f/min)",
					got.Round(time.Second), want.Round(time.Second), tc.maxError, c.Ambient, c.K*60)
			}
		})
	}
}

func TestFitCoolingNeedsData(t *testing.T) {
	if _, ok := estimate.FitCooling(cooling(21, 0.016/60, time.Minute), 21); ok {
		t.Error("fitted one minute of data")
	}
}

func TestSlope(t *testing.T) {
	var pts []estimate.Point
	for i := range 60 {
		pts = append(pts, estimate.Point{Time: t0.Add(time.Duration(i) * 5 * time.Second), Temp: 20 + float64(i)*0.125})
	}

	got, ok := estimate.Slope(pts, 2*time.Minute)
	if !ok || math.Abs(got*60-1.5) > 1e-9 {
		t.Errorf("slope = %v °C/min, want 1.5", got*60)
	}
}

func TestCoolingTime(t *testing.T) {
	c := estimate.Cooling{Ambient: 21, K: 0.02 / 60}

	if _, ok := c.Time(84, 20); ok {
		t.Error("cooling below the ambient temperature has a time")
	}

	d, ok := c.Time(84, 45)
	if !ok || math.Abs(c.Temp(84, d)-45) > 1e-9 {
		t.Errorf("Temp(Time(45)) = %v", c.Temp(84, d))
	}
}

func BenchmarkFitCooling(b *testing.B) {
	pts := cooling(21, 0.016/60, 15*time.Minute)

	for b.Loop() {
		estimate.FitCooling(pts, 21)
	}
}
