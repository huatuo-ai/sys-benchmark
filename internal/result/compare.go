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

package result

import (
	"fmt"
	"math"
	"slices"
)

type Difference struct {
	Case      int      `json:"case,omitempty"`
	Round     int      `json:"round"`
	Metric    string   `json:"metric"`
	Baseline  float64  `json:"baseline"`
	Candidate float64  `json:"candidate"`
	Delta     float64  `json:"delta"`
	Percent   *float64 `json:"percent,omitempty"`
}

// Compare requires both sides to contain the same measured directions and units.
func Compare(a, b Sample) ([]Difference, error) {
	if a.Group == "candidate" {
		a, b = b, a
	}
	if a.Group != "baseline" || b.Group != "candidate" || a.Case != b.Case || a.Round != b.Round || a.Error != "" || b.Error != "" || a.InvalidReason != "" || b.InvalidReason != "" {
		return nil, fmt.Errorf("incomplete pair in round %d", a.Round)
	}
	if len(a.Metrics) == 0 || len(a.Metrics) != len(b.Metrics) {
		return nil, fmt.Errorf("incompatible metric sets in round %d", a.Round)
	}
	var keys []string
	for k := range a.Metrics {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var differences []Difference
	for _, k := range keys {
		base := a.Metrics[k]
		candidate, ok := b.Metrics[k]
		if !ok {
			return nil, fmt.Errorf("candidate missing %s in round %d", k, a.Round)
		}
		if math.IsNaN(base) || math.IsInf(base, 0) || math.IsNaN(candidate) || math.IsInf(candidate, 0) {
			return nil, fmt.Errorf("non-finite metric %s", k)
		}
		diff := Difference{
			Case:      a.Case,
			Round:     a.Round,
			Metric:    k,
			Baseline:  base,
			Candidate: candidate,
			Delta:     candidate - base,
		}
		if base != 0 {
			pct := 100 * diff.Delta / base
			diff.Percent = &pct
		}
		differences = append(differences, diff)
	}
	return differences, nil
}
