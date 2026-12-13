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

package measurement

import (
	"fmt"
	"math"
)

// PairAggregate contains exactly the same rounds on both sides of a comparison.
type PairAggregate struct {
	BaselineSum  float64
	CandidateSum float64
	ByRound      map[int]*Difference
}

func (p *PairAggregate) Means() (baseline, candidate float64) {
	n := float64(len(p.ByRound))
	return p.BaselineSum / n, p.CandidateSum / n
}

// Aggregate validates archived pair identities and computes per-case sums once.
func Aggregate(differences []Difference, cases, rounds int, caseRounds map[int]int, skipped map[int]string) (map[int]map[string]*PairAggregate, error) {
	cases = max(1, cases)
	groups := make(map[int]map[string]*PairAggregate)
	for i := range differences {
		difference := &differences[i]
		number := difference.Case
		expected := rounds
		if n, ok := caseRounds[number]; ok {
			expected = n
		}
		if number < 1 || number > cases || difference.Round < 1 || difference.Round > expected {
			return nil, fmt.Errorf("invalid archived case %d round %d", difference.Case, difference.Round)
		}
		if skipped[number] != "" {
			return nil, fmt.Errorf("archived measurement in skipped case %d", number)
		}
		if math.IsNaN(difference.Baseline) || math.IsInf(difference.Baseline, 0) || math.IsNaN(difference.Candidate) || math.IsInf(difference.Candidate, 0) {
			return nil, fmt.Errorf("non-finite archived metric %s", difference.Metric)
		}
		if groups[number] == nil {
			groups[number] = make(map[string]*PairAggregate)
		}
		pair := groups[number][difference.Metric]
		if pair == nil {
			pair = &PairAggregate{ByRound: make(map[int]*Difference)}
			groups[number][difference.Metric] = pair
		}
		if _, duplicate := pair.ByRound[difference.Round]; duplicate {
			return nil, fmt.Errorf("duplicate case %d round %d metric %q", number, difference.Round, difference.Metric)
		}
		pair.ByRound[difference.Round] = difference
		pair.BaselineSum += difference.Baseline
		pair.CandidateSum += difference.Candidate
		if math.IsInf(pair.BaselineSum, 0) || math.IsInf(pair.CandidateSum, 0) {
			return nil, fmt.Errorf("paired sum overflows in case %d round %d metric %q", number, difference.Round, difference.Metric)
		}
	}
	return groups, nil
}

// Change is shared by pair calculation and presentation of aggregated values.
func Change(baseline, candidate float64) (float64, *float64) {
	delta := candidate - baseline
	if baseline == 0 {
		return delta, nil
	}
	percent := 100 * delta / baseline
	return delta, &percent
}
