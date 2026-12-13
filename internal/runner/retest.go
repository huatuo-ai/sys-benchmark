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
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/impact"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

func saveLedger(dir string, l *result.RetestLog) error {
	path := filepath.Join(dir, result.RetestFile)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return result.Save(path, l)
}

// InspectRetests also previews the queue for a completed pre-retest archive.
// Listing never initializes a ledger or changes the published measurements.
func InspectRetests(dir string, m *result.Manifest) (*result.RetestLog, error) {
	ledger, err := result.LoadRetests(dir, m)
	if !errors.Is(err, os.ErrNotExist) {
		return ledger, err
	}
	status, err := ReadStatus(dir)
	if err != nil {
		return nil, err
	}
	if status.State != "completed" && status.State != "interrupted" {
		return nil, fmt.Errorf("initial sweep is not complete (state %s)", status.State)
	}
	s, err := initialMeasurements(dir, m, false)
	if err != nil {
		return nil, err
	}
	if status.State == "interrupted" {
		// A worker can exit after its last sample and before freezing the queue.
		// ReplayPairs has already checked the uniqueness of each case/round/arm.
		expected := (len(m.Plan.Combinations) - len(m.Skipped)) * m.Plan.Rounds * 2
		if len(s.Samples) != expected || s.Error != "" {
			return nil, fmt.Errorf("initial sweep is incomplete")
		}
		for _, sample := range s.Samples {
			if sample.Error != "" || sample.Case < 1 || sample.Case > len(m.Plan.Combinations) || sample.Round > m.Plan.Rounds || m.Skipped[sample.Case] != "" {
				return nil, fmt.Errorf("initial sweep is incomplete at case %d", sample.Case)
			}
		}
	}
	policy := config.DefaultRetestPolicy()
	if m.Plan.Retest != nil {
		policy = *m.Plan.Retest
	}
	return impact.PlanRetests(m, s, policy)
}

func Resume(ctx context.Context, dir string, scenarios map[string]Scenario, ids []int, wait bool) error {
	var m result.Manifest
	if err := result.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return err
	}
	if m.Directory != dir || filepath.Join(m.Plan.Environment.ResultsDir, m.ID) != dir {
		return fmt.Errorf("retest requires the original run directory")
	}
	lock, err := acquireHost(ctx, m.Plan.Environment.ResultsDir, scenarios)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Reload after recovery: it may have resolved a previously running attempt.
	if err = result.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return err
	}
	scenario, ok := scenarios[m.Plan.Name]
	if !ok {
		return fmt.Errorf("unknown scenario %q", m.Plan.Name)
	}
	if err = scenario.Validate(m.Plan); err != nil {
		return err
	}
	ledger, err := InspectRetests(dir, &m)
	if err != nil {
		return err
	}
	if err = recoverAttempts(dir, &m, ledger); err != nil {
		return err
	}
	states := make(map[int]string, len(ledger.Cases))
	for _, c := range ledger.Cases {
		states[c.ID] = c.State(ledger.Policy.MaxRounds)
	}
	var args []string
	for _, id := range ids {
		state, ok := states[id]
		if !ok {
			return fmt.Errorf("组合 %d 未进入复核名单", id)
		}
		if state == "exhausted" {
			return fmt.Errorf("组合 %d 复测次数已耗尽", id)
		}
		args = append(args, strconv.Itoa(id))
	}
	if len(ids) == 0 {
		for _, state := range states {
			if state == "retry" || state == "pending" {
				args = []string{"all"}
				break
			}
		}
		if len(args) == 0 && !ledger.Complete() {
			return fmt.Errorf("复测次数已耗尽，详见 %s", result.RetestFile)
		}
	}
	if len(args) == 0 {
		args = []string{"all"}
	}
	if ledger.Complete() {
		st, err := ReadStatus(dir)
		if err != nil {
			return err
		}
		if st.State == "completed" {
			return nil
		}
	}
	if _, err = os.Stat(filepath.Join(dir, result.RetestFile)); errors.Is(err, os.ErrNotExist) {
		if err = saveLedger(dir, ledger); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	err = launchWorker(lock, dir, args, wait)
	if err != nil && wait {
		st, readErr := ReadStatus(dir)
		if readErr == nil && st.Error != "" {
			return fmt.Errorf("%s: %w", st.Error, err)
		}
	}
	return err
}

// Measurements reads one consistent snapshot. A missing final summary is rebuilt
// from the per-sample measurements and the successful attempts in the ledger.
func Measurements(dir string, partial bool) (*result.Manifest, *result.Summary, error) {
	var m result.Manifest
	if err := result.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return nil, nil, err
	}
	status, err := ReadStatus(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	if err == nil && status.State != "completed" && !partial {
		return nil, nil, fmt.Errorf("运行状态 %s；诊断导出请使用 --partial", status.State)
	}
	l, err := result.LoadRetests(dir, &m)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	if !partial && status.State == "" && (m.Plan.Retest != nil || l != nil) {
		return nil, nil, fmt.Errorf("missing archived run status")
	}
	if m.Plan.Retest != nil && l == nil && !partial {
		return nil, nil, fmt.Errorf("missing retest ledger")
	}
	if l != nil && !l.Complete() && !partial {
		return nil, nil, fmt.Errorf("复核未全部通过，详见 %s", result.RetestFile)
	}
	var s result.Summary
	err = result.Load(filepath.Join(dir, "result.json"), &s)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	legacy := m.Plan.Name == "iotracing" && m.Plan.Retest == nil && l == nil
	if err != nil || legacy || (partial && l != nil) {
		rebuilt, err := initialMeasurements(dir, &m, partial)
		if err != nil {
			return nil, nil, err
		}
		if l != nil {
			if err := mergeAccepted(dir, &m, rebuilt, l); err != nil {
				return nil, nil, err
			}
		}
		s = *rebuilt
	}
	s.Retest = l
	if s.Error != "" && !partial && (status.State != "" || m.Plan.Retest != nil || l != nil) {
		return nil, nil, fmt.Errorf("运行失败: %s", s.Error)
	}
	if partial {
		s.Error = "诊断导出（部分数据） " + status.Error
	}
	return &m, &s, nil
}

// Finish the attempt only after all available sample records are durable.
func finishAttempt(m *result.Manifest, l *result.RetestLog, id int, a *result.Attempt, batch *result.Summary, measurementErr error) error {
	issues, err := impact.ReviewCase(&m.Plan, l.Policy, id, batch.Differences)
	if err != nil {
		return err
	}
	a.ValidPairs = batch.ValidPairs
	a.Issues = issues
	if measurementErr != nil {
		a.Issues = append(a.Issues, result.Deviation{
			Rule:   "execution",
			Detail: measurementErr.Error(),
		})
	}
	a.State = "passed"
	if len(a.Issues) > 0 {
		a.State = "failed"
	}
	return nil
}
