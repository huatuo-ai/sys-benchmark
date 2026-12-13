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

package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/impact"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/fio"
)

// The sample journal is immutable across retests. Older runs may also have a
// published fio merge whose accepted cases must survive a subsequent retest.
func initialMeasurements(dir string, m *result.Manifest, partial bool) (*result.Summary, error) {
	s, err := result.ReplayPairs(filepath.Join(dir, "samples.jsonl"), m.Schema, m.ID, partial)
	if errors.Is(err, os.ErrNotExist) && m.Plan.Retest == nil {
		s = &result.Summary{}
		err = result.Load(filepath.Join(dir, "result.json"), s)
		if err == nil && (s.ID != m.ID || s.Schema != m.Schema) {
			return nil, fmt.Errorf("initial sample journal unavailable for %s", m.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	if m.Plan.Name != "iotracing" || m.Plan.Retest != nil {
		return s, nil
	}
	pub := filepath.Join(filepath.Dir(filepath.Dir(dir)), "reports", m.ID)
	var merged struct {
		ID     string `json:"original_run"`
		Retest string `json:"retest"`
		Cases  []struct {
			Case     int                                                  `json:"case"`
			Source   string                                               `json:"source"`
			Workload config.IOCase                                        `json:"workload"`
			Pairs    []struct{ Baseline, Candidate struct{ Fio string } } `json:"pairs"`
		} `json:"cases"`
	}
	if err := result.Load(filepath.Join(pub, "merged-data.json"), &merged); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	if merged.ID != m.ID || !filepath.IsLocal(merged.Retest) || filepath.Base(merged.Retest) != merged.Retest || len(merged.Cases) != len(m.Plan.Cases) {
		return nil, fmt.Errorf("invalid prior merge for %s", m.ID)
	}
	retest := filepath.Join(pub, merged.Retest)
	f, err := os.Open(filepath.Join(retest, "observations.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	observations := make(map[string]result.Sample)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 4<<20)
	for scan.Scan() {
		var o struct {
			Kind   string
			Sample result.Sample
		}
		if err := json.Unmarshal(scan.Bytes(), &o); err != nil {
			return nil, err
		}
		if o.Kind != "AB" {
			continue
		}
		if !filepath.IsLocal(o.Sample.Raw) {
			return nil, fmt.Errorf("invalid prior raw sample %q", o.Sample.Raw)
		}
		path := filepath.Join(retest, "measurement", o.Sample.Raw, "fio.json")
		if _, duplicate := observations[path]; duplicate {
			return nil, fmt.Errorf("duplicate prior fio sample %s", path)
		}
		observations[path] = o.Sample
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	s.CaseRounds = make(map[int]int)
	for i, c := range merged.Cases {
		w := m.Plan.Cases[i]
		if c.Case != i+1 || c.Workload.Mode != w.Mode || c.Workload.Depth != w.Depth || c.Workload.Jobs != w.Jobs || c.Workload.Block != w.Block {
			return nil, fmt.Errorf("prior merge workload mismatch at %d", i+1)
		}
		if c.Source == "original" {
			continue
		}
		if c.Source != "retest" || len(c.Pairs) == 0 {
			return nil, fmt.Errorf("invalid prior merge source for %d", c.Case)
		}
		var accepted result.Summary
		for j, p := range c.Pairs {
			var pair [2]result.Sample
			for k, ref := range []string{p.Baseline.Fio, p.Candidate.Fio} {
				if !filepath.IsLocal(ref) {
					return nil, fmt.Errorf("invalid prior fio path %q", ref)
				}
				path := filepath.Join(pub, ref)
				sample, ok := observations[path]
				if !ok || sample.Case != c.Case || sample.Group != []string{"baseline", "candidate"}[k] {
					return nil, fmt.Errorf("prior pair does not match case %d: %s", c.Case, ref)
				}
				delete(observations, path)
				sample.Metrics, err = fio.Parse(path, m.Plan.Duration)
				if err != nil {
					return nil, err
				}
				sample.Raw, err = filepath.Rel(dir, filepath.Dir(path))
				if err != nil {
					return nil, err
				}
				sample.Round = j + 1
				pair[k] = sample
			}
			ds, err := result.Compare(pair[0], pair[1])
			if err != nil {
				return nil, err
			}
			accepted.Samples = append(accepted.Samples, pair[:]...)
			accepted.Differences = append(accepted.Differences, ds...)
			accepted.ValidPairs++
		}
		s.Replace(c.Case, &accepted)
		s.CaseRounds[c.Case] = accepted.ValidPairs
	}
	return s, nil
}

func mergeAccepted(dir string, m *result.Manifest, s *result.Summary, l *result.RetestLog) error {
	for _, c := range l.Cases {
		if c.State(l.Policy.MaxRounds) != "passed" {
			continue
		}
		a := c.Attempts[len(c.Attempts)-1]
		accepted, err := result.ReplayPairs(filepath.Join(dir, a.Raw, "samples.jsonl"), m.Schema, m.ID, false)
		if err != nil {
			return err
		}
		if accepted.ValidPairs != m.Plan.Rounds || len(accepted.Samples) != 2*m.Plan.Rounds {
			return fmt.Errorf("incomplete accepted retest for case %d", c.ID)
		}
		for _, v := range accepted.Samples {
			if v.Case != c.ID || v.Round > m.Plan.Rounds || v.Raw != filepath.Join(a.Raw, fmt.Sprintf("%03d-%s", v.Round, v.Group)) {
				return fmt.Errorf("invalid accepted sample for case %d", c.ID)
			}
		}
		issues, err := impact.ReviewCase(&m.Plan, l.Policy, c.ID, accepted.Differences)
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			return fmt.Errorf("accepted measurements no longer pass for case %d", c.ID)
		}
		s.Replace(c.ID, accepted)
	}
	s.Retest = l
	return nil
}
