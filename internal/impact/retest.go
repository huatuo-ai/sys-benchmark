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

package impact

import (
	"fmt"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

// PlanRetests freezes the queue after every initial workload has finished.
func PlanRetests(m *result.Manifest, s *result.Summary, policy config.RetestPolicy) (*result.RetestLog, error) {
	if len(m.Plan.Combinations) == 0 {
		return nil, fmt.Errorf("archive lacks the workload definitions required for retesting")
	}
	byCase := make(map[int][]result.Difference)
	for _, d := range s.Differences {
		if d.Case < 1 || d.Case > len(m.Plan.Combinations) {
			return nil, fmt.Errorf("invalid case in paired data: %d", d.Case)
		}
		byCase[d.Case] = append(byCase[d.Case], d)
	}
	ledger := &result.RetestLog{
		ID:     m.ID,
		Policy: policy,
		Cases:  []result.RetestCase{},
	}
	for i, combination := range m.Plan.Combinations {
		id := i + 1
		if _, accepted := s.CaseRounds[id]; accepted || m.Skipped[id] != "" {
			continue
		}
		issues, err := ReviewCase(&m.Plan, policy, id, byCase[id])
		if err != nil {
			return nil, err
		}
		if len(issues) > 0 {
			ledger.Cases = append(ledger.Cases, result.RetestCase{
				ID:          id,
				Description: combination.Description(),
				Initial:     issues,
				Attempts:    []result.Attempt{},
			})
		}
	}
	return ledger, nil
}

// ReviewCase uses the scenario's business metrics regardless of the chart
// selection. Re-evaluating each batch also records newly failing metrics.
func ReviewCase(plan *config.Plan, policy config.RetestPolicy, id int, diffs []result.Difference) ([]result.Deviation, error) {
	rules, err := rulesForScenario(plan.Name)
	if err != nil {
		return nil, err
	}
	row := caseComparison{
		caseNumber:      id,
		byArchiveMetric: make(map[string]*metricPairs),
	}
	if plan.Name == "iotracing" {
		if id < 1 || id > len(plan.Cases) {
			return nil, fmt.Errorf("missing fio workload for case %d", id)
		}
		row.io = plan.Cases[id-1]
	}
	for i := range diffs {
		d := &diffs[i]
		if d.Case != id || d.Round < 1 || d.Round > plan.Rounds {
			return nil, fmt.Errorf("invalid pair in case %d: case %d round %d", id, d.Case, d.Round)
		}
		if err := row.addPair(d); err != nil {
			return nil, err
		}
	}
	var metrics []string
	for _, metric := range rules.metrics {
		switch metric.selector {
		case "throughput", "ops", "p99":
			if metric.appliesTo(&row) {
				metrics = append(metrics, metric.archiveName)
			}
		}
	}
	return result.Screen(policy, metrics, diffs, plan.Rounds), nil
}
