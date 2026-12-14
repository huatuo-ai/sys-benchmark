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
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/document"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func recoverRun(ctx context.Context, dir string) error {
	if dir == "" {
		return nil
	}
	previous, err := ReadStatus(dir)
	if err != nil {
		return fmt.Errorf("inspect previous run %s: %w", dir, err)
	}
	terminal := previous.State == "failed" || previous.State == "pending"
	if previous.State == "completed" || previous.Cleanup == cleanupRecovered || (terminal && previous.Cleanup == cleanupDone) {
		return nil
	}
	if previous.State == "running" {
		return fmt.Errorf("previous worker still active at %s", dir)
	}
	var m measurement.Manifest
	if err = readManifest(dir, &m); err != nil {
		return err
	}
	if m.ID != previous.ID {
		return errors.New("mismatched previous manifest")
	}
	if m.Directory != "" && m.Directory != dir {
		return fmt.Errorf("copied archive cannot recover original resources")
	}
	rec := &measurement.Archive{Dir: dir, Manifest: &m}
	err = errors.Join(execution.Cleanup(ctx, rec), execution.CleanupContainers(ctx, rec), cleanupData(ctx, &m))
	if err != nil {
		return fmt.Errorf("recover previous run %s: %w", dir, err)
	}
	if err = restoreReport(dir, &m, &previous); err != nil {
		return err
	}
	previous.Cleanup = cleanupRecovered
	previous.Updated = time.Now()
	return measurement.Save(filepath.Join(dir, "status.json"), &previous)
}

// Reconstruct completed pairs after a worker was terminated between samples.
func restoreReport(dir string, m *measurement.Manifest, status *Status) error {
	s, err := initialMeasurements(dir, m, true)
	if errors.Is(err, os.ErrNotExist) {
		s = &measurement.Summary{
			Schema: m.Schema,
			ID:     m.ID,
		}
	} else if err != nil {
		return err
	}
	s.Cleanup = cleanupRecovered
	if status.Error != "" {
		s.Error = status.Error
	} else {
		s.Error = strings.TrimSpace("worker interrupted during " + status.Phase + " " + s.Error)
	}
	ledger, err := measurement.LoadRetests(dir, m)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if ledger != nil {
		if err := recoverAttempts(dir, m, ledger); err != nil {
			return err
		}
		if err := mergeAccepted(dir, m, s, ledger); err != nil {
			return err
		}
	}
	status.ValidPairs = s.ValidPairs
	if ledger != nil {
		status.Completed = len(m.Plan.Combinations) - len(m.Skipped)
	} else if m.Plan.Rounds > 0 {
		status.Completed = s.ValidPairs / m.Plan.Rounds
	}
	status.Skipped = len(m.Skipped)
	status.Error = s.Error
	if err = measurement.Save(filepath.Join(dir, "manifest.json"), m); err != nil {
		return err
	}
	if err = measurement.Save(filepath.Join(dir, "result.json"), s); err != nil {
		return err
	}
	if m.Plan.Retest != nil || ledger != nil {
		return nil
	}
	return document.Export(&measurement.Archive{Dir: dir, Manifest: m, Summary: s}, dir, nil)
}

// A started attempt consumes its number even if its worker dies between arms.
func recoverAttempts(dir string, m *measurement.Manifest, l *measurement.RetestLog) error {
	for i := range l.Cases {
		c := &l.Cases[i]
		if c.State(l.Policy.MaxRounds) != "running" {
			continue
		}
		a := &c.Attempts[len(c.Attempts)-1]
		batch, err := measurement.ReplayPairs(filepath.Join(dir, a.Raw, "samples.jsonl"), m, a.Schema == 0 && m.InitialSchema != 0, true)
		if errors.Is(err, os.ErrNotExist) {
			batch = &measurement.Summary{}
		} else if err != nil {
			return err
		}
		var interrupted error
		if batch.ValidPairs != m.Plan.Rounds || batch.Error != "" {
			interrupted = fmt.Errorf("retest interrupted with %d/%d valid pairs", batch.ValidPairs, m.Plan.Rounds)
		}
		if err := finishAttempt(m, l, c.ID, a, batch, interrupted); err != nil {
			return err
		}
		return saveLedger(dir, l)
	}
	return nil
}
