// Copyright 2026 The HuaTuo Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package yaxis computes the scale of a single plot in the metric's own unit.
package yaxis

import (
	"fmt"
	"math"
	"slices"
	"strconv"
)

// Intervals is the number of equal-height intervals in every plot.
const Intervals = 4

// Policy describes the display resolution and domain of a metric.
type Policy struct {
	Resolution  float64
	NonNegative bool
	AllowLog    bool
}

// Tick gives the original-unit value and display label of a grid line.
type Tick struct {
	Value float64
	Label string
}

// Scale holds the five ticks in ascending order.
type Scale struct {
	Ticks       [Intervals + 1]Tick
	Logarithmic bool
	AllZero     bool
}

// Build uses the values drawn in one plot. It sorts the caller's scratch slice in place.
func Build(values []float64, policy Policy) (Scale, error) {
	if len(values) == 0 || !(policy.Resolution > 0) || math.IsInf(policy.Resolution, 0) {
		return Scale{}, fmt.Errorf("axis needs data and a finite positive display resolution")
	}
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || policy.NonNegative && v < 0 {
			return Scale{}, fmt.Errorf("value %g outside axis domain", v)
		}
	}

	slices.Sort(values)
	low, high := values[0], values[len(values)-1]
	scale := Scale{AllZero: low == 0 && high == 0}
	var start, step float64
	switch {
	case scale.AllZero:
		step = policy.Resolution
	case policy.AllowLog && low > 0 && low <= high/10:
		scale.Logarithmic = true
		minExp, maxExp := math.Log10(low), math.Log10(high)
		padding := (maxExp - minExp) * 0.1
		start = minExp - padding
		step = (maxExp + padding - start) / Intervals
	default:
		mid := len(values) / 2
		median := values[(len(values)-1)/2]/2 + values[mid]/2
		span := max(high-low, math.Abs(median)*0.1, Intervals*policy.Resolution)
		center := low/2 + high/2
		lower, upper := center-0.6*span, center+0.6*span
		if policy.NonNegative && lower < 0 {
			upper -= lower
			lower = 0
		}

		var ok bool
		start, step, ok = linearGrid(lower, upper, center, policy.NonNegative)
		if !ok {
			return Scale{}, fmt.Errorf("cannot fit four finite intervals around %g to %g", low, high)
		}
	}

	for i := range scale.Ticks {
		value := start + float64(i)*step
		if scale.Logarithmic {
			value = math.Pow(10, value)
		}
		if math.IsInf(value, 0) || math.IsNaN(value) || scale.Logarithmic && value == 0 ||
			i > 0 && value <= scale.Ticks[i-1].Value {
			return Scale{}, fmt.Errorf("unrepresentable axis tick for %g to %g", low, high)
		}

		// Linear steps have at most two significant digits and the minimum
		// relative span keeps adjacent labels distinct. Round log ticks for display only.
		precision := 6
		if scale.Logarithmic {
			precision = 3
		}
		scale.Ticks[i] = Tick{
			Value: value,
			Label: strconv.FormatFloat(value, 'g', precision, 64),
		}
	}

	return scale, nil
}

// Find the smallest aligned four-step grid that covers the padded bounds.
func linearGrid(lower, upper, center float64, nonNegative bool) (start, step float64, ok bool) {
	minStep := (upper - lower) / Intervals
	if !(minStep > 0) || math.IsInf(minStep, 0) {
		return 0, 0, false
	}

	for exponent := int(math.Floor(math.Log10(minStep))); exponent <= 308; exponent++ {
		unit := math.Pow10(exponent)
		for _, multiple := range [...]float64{1, 2, 2.5, 5} {
			step = multiple * unit
			if step < minStep || math.IsInf(step, 0) {
				continue
			}

			first := math.Ceil(upper/step) - Intervals
			last := math.Floor(lower / step)
			if nonNegative {
				first = max(first, 0)
			}
			if first <= last {
				nearest := math.Round(center/step - Intervals/2)
				return max(first, min(nearest, last)) * step, step, true
			}
		}
	}

	return 0, 0, false
}

// Fraction maps a measured value to a height from zero (bottom) to one (top).
func (s *Scale) Fraction(value float64) float64 {
	low, high := s.Ticks[0].Value, s.Ticks[Intervals].Value
	if s.Logarithmic {
		low, high, value = math.Log10(low), math.Log10(high), math.Log10(value)
	}
	return (value - low) / (high - low)
}
