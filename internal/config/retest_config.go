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

package config

import (
	"fmt"
	"math"
)

type RetestOptions struct {
	MaxRounds   *int     `yaml:"max-rounds,omitempty"`
	MeanPercent *float64 `yaml:"mean_abs_change_pct,omitempty"`
	PairPercent *float64 `yaml:"pair_abs_change_pct,omitempty"`
}

type RetestPolicy struct {
	MaxRounds   int     `json:"max-rounds"`
	MeanPercent float64 `json:"mean_abs_change_pct"`
	PairPercent float64 `json:"pair_abs_change_pct"`
}

func DefaultRetestPolicy() RetestPolicy {
	return RetestPolicy{
		MaxRounds:   3,
		MeanPercent: 5,
		PairPercent: 10,
	}
}

func (o RetestOptions) apply(p *RetestPolicy) error {
	if o.MaxRounds != nil {
		p.MaxRounds = *o.MaxRounds
	}
	if o.MeanPercent != nil {
		p.MeanPercent = *o.MeanPercent
	}
	if o.PairPercent != nil {
		p.PairPercent = *o.PairPercent
	}
	return p.Validate()
}

func (p RetestPolicy) Validate() error {
	if p.MaxRounds < 1 {
		return fmt.Errorf("retest.max-rounds must be positive")
	}
	for _, v := range []float64{p.MeanPercent, p.PairPercent} {
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("retest thresholds must be finite positive percentages")
		}
	}
	return nil
}
