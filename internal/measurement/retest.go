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
	"path/filepath"
	"slices"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

const RetestFile = "retest/retest.json"

type Deviation struct {
	Metric string   `json:"metric,omitempty"`
	Rule   string   `json:"rule"`
	Round  int      `json:"round,omitempty"`
	Change *float64 `json:"change_pct,omitempty"`
	Limit  float64  `json:"limit_pct,omitempty"`
	Detail string   `json:"detail,omitempty"`
}

type Attempt struct {
	Schema     int         `json:"schema_version,omitempty"`
	State      string      `json:"state"`
	Raw        string      `json:"raw"`
	ValidPairs int         `json:"valid_pairs"`
	Issues     []Deviation `json:"issues,omitempty"`
}

type RetestCase struct {
	ID          int         `json:"id"`
	Description string      `json:"description"`
	Initial     []Deviation `json:"initial_failures"`
	Attempts    []Attempt   `json:"attempts"`
}

type RetestLog struct {
	ID     string              `json:"run_id"`
	Policy config.RetestPolicy `json:"policy"`
	Cases  []RetestCase        `json:"cases"`
}

func (c RetestCase) State(maxRounds int) string {
	n := len(c.Attempts)
	if n == 0 {
		return "pending"
	}
	if last := c.Attempts[n-1].State; last != "failed" {
		return last
	}
	if n >= maxRounds {
		return "exhausted"
	}
	return "retry"
}

func (l *RetestLog) Complete() bool {
	for _, c := range l.Cases {
		if c.State(l.Policy.MaxRounds) != "passed" {
			return false
		}
	}
	return true
}

func AttemptPath(id, number int) string {
	return filepath.Join("retest", "raw", fmt.Sprint(id), fmt.Sprintf("%02d", number))
}

// Check persisted IDs, attempt paths and transitions before reusing the ledger.
func (l *RetestLog) Validate(m *Manifest) error {
	if l.ID != m.ID {
		return fmt.Errorf("retest ledger belongs to %q", l.ID)
	}
	if err := l.Policy.Validate(); err != nil {
		return err
	}
	if m.Plan.Retest != nil && l.Policy != *m.Plan.Retest {
		return fmt.Errorf("retest policy differs from archived plan")
	}
	if l.Cases == nil {
		return fmt.Errorf("missing retest case list")
	}
	previous := 0
	running := false
	for _, c := range l.Cases {
		if c.ID <= previous || c.ID > len(m.Plan.Combinations) || len(c.Attempts) > l.Policy.MaxRounds || len(c.Initial) == 0 {
			return fmt.Errorf("invalid retest case %d", c.ID)
		}
		previous = c.ID
		for j, a := range c.Attempts {
			if a.Schema != SchemaVersion && !(a.Schema == 0 && m.InitialSchema != 0) {
				return fmt.Errorf("unsupported journal schema for case %d attempt %d", c.ID, j+1)
			}
			if a.Raw != AttemptPath(c.ID, j+1) || (a.State != "failed" && a.State != "passed" && a.State != "running") || (a.State != "failed" && j+1 != len(c.Attempts)) {
				return fmt.Errorf("invalid retest case %d attempt %d", c.ID, j+1)
			}
			if a.ValidPairs < 0 || a.ValidPairs > m.Plan.Rounds || (a.State == "failed" && len(a.Issues) == 0) {
				return fmt.Errorf("invalid retest evidence for case %d attempt %d", c.ID, j+1)
			}
			if a.State == "running" {
				if running || a.ValidPairs != 0 || len(a.Issues) != 0 {
					return fmt.Errorf("invalid running attempt for case %d", c.ID)
				}
				running = true
			}
			if a.State == "passed" && (len(a.Issues) > 0 || a.ValidPairs != m.Plan.Rounds) {
				return fmt.Errorf("incomplete accepted attempt for case %d", c.ID)
			}
		}
	}
	return nil
}

// Screen uses unrounded paired measurements. Retain every breached rule,
// including a large single pair hidden by the ratio of the two group means.
func Screen(policy config.RetestPolicy, metrics []string, diffs []Difference, rounds int) []Deviation {
	var issues []Deviation
	if len(metrics) == 0 {
		return []Deviation{{
			Rule:   "missing",
			Detail: "missing workload metrics",
		}}
	}
	for _, metric := range metrics {
		var base, candidate float64
		count := 0
		for _, d := range diffs {
			if d.Metric != metric {
				continue
			}
			count++
			base += d.Baseline
			candidate += d.Candidate
			if d.Baseline == 0 {
				if d.Candidate != 0 {
					issues = append(issues, Deviation{
						Metric: metric,
						Rule:   "zero_baseline",
						Round:  d.Round,
					})
				}
				continue
			}
			pct := 100 * (d.Candidate - d.Baseline) / d.Baseline
			if math.Abs(pct) >= policy.PairPercent {
				issues = append(issues, Deviation{
					Metric: metric,
					Rule:   "pair",
					Round:  d.Round,
					Change: &pct,
					Limit:  policy.PairPercent,
				})
			}
		}
		if count != rounds {
			issues = append(issues, Deviation{
				Metric: metric,
				Rule:   "incomplete",
				Detail: fmt.Sprintf("valid pairs %d/%d", count, rounds),
			})
		}
		if base != 0 {
			pct := 100 * (candidate - base) / base
			if math.Abs(pct) >= policy.MeanPercent {
				issues = append(issues, Deviation{
					Metric: metric,
					Rule:   "mean",
					Change: &pct,
					Limit:  policy.MeanPercent,
				})
			}
		}
	}
	return issues
}

// Replace a case as a unit, including resource diagnostics and sample evidence.
func (s *Summary) Replace(id int, accepted *Summary) {
	oldRounds := map[int]bool{}
	s.Differences = slices.DeleteFunc(s.Differences, func(d Difference) bool {
		if d.Case != id {
			return false
		}
		oldRounds[d.Round] = true
		return true
	})
	s.Samples = slices.DeleteFunc(s.Samples, func(sample Sample) bool { return sample.Case == id })
	s.Differences = append(s.Differences, accepted.Differences...)
	s.Samples = append(s.Samples, accepted.Samples...)
	s.ValidPairs += accepted.ValidPairs - len(oldRounds)
}

// DescribeDeviations formats the failed checks for the retest listing.
func DescribeDeviations(issues []Deviation) string {
	var fields []string
	for _, issue := range issues {
		label := issue.Metric
		if issue.Round > 0 {
			label += fmt.Sprintf(" round %d", issue.Round)
		}
		switch issue.Rule {
		case "mean", "pair":
			if issue.Change != nil {
				label += fmt.Sprintf(" %s %+.2f%% (limit %g%%)", issue.Rule, *issue.Change, issue.Limit)
			}
		case "zero_baseline":
			label += " zero baseline with nonzero candidate"
		default:
			label += " " + DiagnosticLabel(issue.Detail)
		}
		fields = append(fields, strings.TrimSpace(label))
	}
	return strings.Join(fields, "; ")
}

func LoadRetests(dir string, m *Manifest) (*RetestLog, error) {
	var l RetestLog
	if err := Load(filepath.Join(dir, RetestFile), &l); err != nil {
		return nil, err
	}
	if err := l.Validate(m); err != nil {
		return nil, err
	}
	return &l, nil
}
