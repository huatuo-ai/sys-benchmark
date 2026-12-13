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

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

// PlanRetests freezes the queue after every initial workload has finished.
func PlanRetests(m *Manifest, s *Summary, policy config.RetestPolicy) (*RetestLog, error) {
	if len(m.Plan.Combinations) == 0 {
		return nil, fmt.Errorf("archive lacks the workload definitions required for retesting")
	}
	byCase := make(map[int][]Difference)
	for _, d := range s.Differences {
		if d.Case < 1 || d.Case > len(m.Plan.Combinations) {
			return nil, fmt.Errorf("invalid case in paired data: %d", d.Case)
		}
		byCase[d.Case] = append(byCase[d.Case], d)
	}
	ledger := &RetestLog{
		ID:     m.ID,
		Policy: policy,
		Cases:  []RetestCase{},
	}
	for i, combination := range m.Plan.Combinations {
		id := i + 1
		if _, accepted := s.CaseRounds[id]; accepted || m.Skipped[id] != "" {
			continue
		}
		issues, err := ReviewCase(m, policy, id, byCase[id])
		if err != nil {
			return nil, err
		}
		if len(issues) > 0 {
			ledger.Cases = append(ledger.Cases, RetestCase{
				ID:          id,
				Description: combination.Description(),
				Initial:     issues,
				Attempts:    []Attempt{},
			})
		}
	}
	return ledger, nil
}

// ReviewCase checks every applicable business metric from the frozen tool description.
func ReviewCase(m *Manifest, policy config.RetestPolicy, id int, diffs []Difference) ([]Deviation, error) {
	if m.Description == nil {
		return nil, fmt.Errorf("missing measurement description")
	}
	if id < 1 || id > len(m.Plan.Combinations) {
		return nil, fmt.Errorf("invalid case %d", id)
	}
	for _, d := range diffs {
		if d.Case != id {
			return nil, fmt.Errorf("unexpected case %d in case %d", d.Case, id)
		}
	}
	groups, err := Aggregate(diffs, len(m.Plan.Combinations), m.Plan.Rounds, nil, m.Skipped)
	if err != nil {
		return nil, err
	}
	var metrics []string
	labels := make(map[string]string)
	for _, def := range m.Description.Definitions {
		if def.Diagnostic || (def.Selector != "throughput" && def.Selector != "ops" && def.Selector != "p99") {
			continue
		}
		key := def.Key.String()
		if series := def.Key.Series; series != "" && groups[id][key] == nil {
			if id > len(m.Plan.Cases) || !m.Plan.Cases[id-1].IncludesDirection(series) {
				continue
			}
		}
		metrics = append(metrics, key)
		labels[key] = def.RawName
	}
	issues := Screen(policy, metrics, diffs, m.Plan.Rounds)
	for i := range issues {
		issues[i].Metric = labels[issues[i].Metric]
	}
	return issues, nil
}
