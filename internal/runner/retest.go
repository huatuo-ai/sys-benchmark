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
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func saveLedger(dir string, l *measurement.RetestLog) error {
	path := filepath.Join(dir, measurement.RetestFile)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return measurement.Save(path, l)
}

func ListRetests(dir string) (*measurement.RetestLog, error) {
	var m measurement.Manifest
	if err := readManifest(dir, &m); err != nil {
		return nil, err
	}
	return inspectRetests(dir, &m)
}

// inspectRetests also previews the queue for a completed pre-retest archive.
// Listing never initializes a ledger or changes the published measurements.
func inspectRetests(dir string, m *measurement.Manifest) (*measurement.RetestLog, error) {
	ledger, err := measurement.LoadRetests(dir, m)
	if !errors.Is(err, os.ErrNotExist) {
		return ledger, err
	}
	status, err := readStatus(dir, m.ID)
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
	return measurement.PlanRetests(m, s, policy)
}

func Resume(ctx context.Context, dir string, ids []int, wait bool) error {
	var m measurement.Manifest
	if err := readManifest(dir, &m); err != nil {
		return err
	}
	if m.Directory != dir || filepath.Join(m.Plan.Environment.ResultsDir, m.ID) != dir {
		return fmt.Errorf("retest requires the original run directory")
	}
	lock, err := acquireHost(ctx, m.Plan.Environment.ResultsDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Reload after recovery: it may have resolved a previously running attempt.
	if err = readManifest(dir, &m); err != nil {
		return err
	}
	if err = validatePlan(m.Plan); err != nil {
		return err
	}
	ledger, err := inspectRetests(dir, &m)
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
			return fmt.Errorf("case %d is not queued for retest", id)
		}
		if state == "exhausted" {
			return fmt.Errorf("case %d: retest limit reached", id)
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
			return fmt.Errorf("retest limit reached, see %s", measurement.RetestFile)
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
	if _, err = os.Stat(filepath.Join(dir, measurement.RetestFile)); errors.Is(err, os.ErrNotExist) {
		if err = saveLedger(dir, ledger); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	err = launchWorker(lock, []string{dir}, args, wait)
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
func Measurements(dir string, partial bool) (*measurement.Archive, error) {
	var m measurement.Manifest
	if err := readManifest(dir, &m); err != nil {
		return nil, err
	}
	status, err := readStatus(dir, m.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil && status.State != "completed" && !partial {
		return nil, fmt.Errorf("run state: %s (use render --partial for diagnostics)", status.State)
	}
	l, err := measurement.LoadRetests(dir, &m)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if !partial && status.State == "" && (m.Plan.Retest != nil || l != nil) {
		return nil, fmt.Errorf("missing archived run status")
	}
	if m.Plan.Retest != nil && l == nil && !partial {
		return nil, fmt.Errorf("missing retest ledger")
	}
	if l != nil && !l.Complete() && !partial {
		return nil, fmt.Errorf("retests have not all passed, see %s", measurement.RetestFile)
	}
	var s measurement.Summary
	err = measurement.ReadSummary(dir, &m, &s)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	legacy := m.InitialSchema != 0 && m.Plan.Method == config.MethodFio && m.Plan.Retest == nil && l == nil
	if err != nil || legacy || (partial && l != nil) {
		rebuilt, err := initialMeasurements(dir, &m, partial)
		if err != nil {
			return nil, err
		}
		if l != nil {
			if err := mergeAccepted(dir, &m, rebuilt, l); err != nil {
				return nil, err
			}
		}
		s = *rebuilt
	}
	s.Retest = l
	if s.Error != "" && !partial && (status.State != "" || m.Plan.Retest != nil || l != nil) {
		return nil, fmt.Errorf("run failed: %s", measurement.DiagnosticLabel(s.Error))
	}
	if partial {
		s.Error = "诊断导出（部分数据） " + status.Error
	}
	return &measurement.Archive{Dir: dir, Manifest: &m, Summary: &s}, nil
}

// Finish the attempt only after all available sample records are durable.
func finishAttempt(m *measurement.Manifest, l *measurement.RetestLog, id int, a *measurement.Attempt, batch *measurement.Summary, measurementErr error) error {
	issues, err := measurement.ReviewCase(m, l.Policy, id, batch.Differences)
	if err != nil {
		return err
	}
	a.ValidPairs = batch.ValidPairs
	a.Issues = issues
	if measurementErr != nil {
		a.Issues = append(a.Issues, measurement.Deviation{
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
