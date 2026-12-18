// Package estimate predicts the temperature: a linear trend for heating and
// Newton's law of cooling, T(t) = Ta + (T0 - Ta) * exp(-k * t), for cooling.
//
// The cooling model starts from the configured ambient temperature and a
// default cooling constant. As the cooling curve is measured, both the
// constant and the ambient temperature (the temperature the liquid is
// heading to, e.g. lower in a cold water bath) are fitted to it. The
// configured ambient temperature acts as a prior, so the fit moves away from
// it only as far as the curvature of the measured data justifies.
package estimate

import (
	"math"
	"time"
)

// DefaultK is the cooling constant (per second) used before it is measured:
// a pot of milk on the kitchen counter cools from 85 to 45 °C at 21 °C
// ambient in about an hour.
const DefaultK = 0.016 / 60

// DefaultHeatRate is the heating rate (°C per second) assumed for future
// heating stages.
const DefaultHeatRate = 1.5 / 60

const (
	// noiseSigma is the expected measurement noise in °C.
	noiseSigma = 0.15
	// priorSigma is how far (in °C) the ambient temperature is expected to
	// differ from the configured one.
	priorSigma = 4.0
	// minFitSpan is the minimum span of the cooling data for a fit.
	minFitSpan = 90 * time.Second
	// minFitDrop is the minimum temperature drop for a fit.
	minFitDrop = 0.5
)

// Point is a measured temperature.
type Point struct {
	Time time.Time
	Temp float64
}

// Slope returns the least squares slope in °C per second of the points
// within the window before the last point.
func Slope(pts []Point, window time.Duration) (float64, bool) {
	if len(pts) < 3 {
		return 0, false
	}

	end := pts[len(pts)-1].Time
	from := len(pts) - 1

	for from > 0 && end.Sub(pts[from-1].Time) <= window {
		from--
	}

	a := pts[from:]
	if len(a) < 3 || end.Sub(a[0].Time) < window/3 {
		return 0, false
	}

	var sx, sy, sxx, sxy float64

	n := float64(len(a))

	for _, p := range a {
		x := p.Time.Sub(a[0].Time).Seconds()
		sx += x
		sy += p.Temp
		sxx += x * x
		sxy += x * p.Temp
	}

	d := n*sxx - sx*sx
	if d == 0 {
		return 0, false
	}

	return (n*sxy - sx*sy) / d, true
}

// Cooling is a Newton's law of cooling model.
type Cooling struct {
	// Ambient is the temperature the liquid cools down to.
	Ambient float64 `json:"ambient"`
	// K is the cooling constant per second.
	K float64 `json:"k"`
	// Fitted tells whether the model was fitted to measured data.
	Fitted bool `json:"fitted"`
}

// Temp returns the temperature after d starting from t0.
func (c Cooling) Temp(t0 float64, d time.Duration) float64 {
	return c.Ambient + (t0-c.Ambient)*math.Exp(-c.K*d.Seconds())
}

// Time returns how long it takes to cool from t0 to target.
func (c Cooling) Time(t0, target float64) (time.Duration, bool) {
	if target >= t0 {
		return 0, true
	}

	if target <= c.Ambient+0.05 || c.K <= 0 {
		return 0, false
	}

	s := math.Log((t0-c.Ambient)/(target-c.Ambient)) / c.K

	return time.Duration(s * float64(time.Second)), true
}

// FitCooling fits the model to the points of a cooling curve. The ambient
// temperature is the configured one used as the prior. It returns false when
// there is not enough data for a fit.
func FitCooling(pts []Point, ambient float64) (Cooling, bool) {
	if len(pts) < 6 {
		return Cooling{}, false
	}

	t0 := pts[0].Time
	span := pts[len(pts)-1].Time.Sub(t0)
	lo, hi := pts[0].Temp, pts[0].Temp

	for _, p := range pts {
		lo, hi = math.Min(lo, p.Temp), math.Max(hi, p.Temp)
	}

	if span < minFitSpan || hi-lo < minFitDrop {
		return Cooling{}, false
	}

	xs := make([]float64, len(pts))
	for i, p := range pts {
		xs[i] = p.Time.Sub(t0).Seconds()
	}

	var best Cooling

	bestCost := math.Inf(1)
	try := func(ta float64) {
		if ta >= lo-0.3 {
			return
		}

		k, a, ok := fitLog(xs, pts, ta)
		if !ok {
			return
		}

		var sse float64

		for i, p := range pts {
			e := p.Temp - (ta + math.Exp(a-k*xs[i]))
			sse += e * e
		}

		d := (ta - ambient) / priorSigma
		if cost := sse/(noiseSigma*noiseSigma) + d*d; cost < bestCost {
			best, bestCost = Cooling{Ambient: ta, K: k, Fitted: true}, cost
		}
	}

	// A coarse search followed by a fine one around the best candidate.
	for ta := ambient - 3*priorSigma; ta < lo-0.3; ta += 0.5 {
		try(ta)
	}

	if best.Fitted {
		c := best.Ambient
		for ta := c - 0.5; ta <= c+0.5; ta += 0.05 {
			try(ta)
		}
	}

	return best, best.Fitted
}

// fitLog fits ln(T - ta) = a - k*x by least squares.
func fitLog(xs []float64, pts []Point, ta float64) (k, a float64, ok bool) {
	var sx, sy, sxx, sxy float64

	n := float64(len(pts))

	for i, p := range pts {
		y := math.Log(p.Temp - ta)
		sx += xs[i]
		sy += y
		sxx += xs[i] * xs[i]
		sxy += xs[i] * y
	}

	d := n*sxx - sx*sx
	if d == 0 {
		return 0, 0, false
	}

	slope := (n*sxy - sx*sy) / d
	if slope >= 0 {
		return 0, 0, false
	}

	return -slope, (sy - slope*sx) / n, true
}
