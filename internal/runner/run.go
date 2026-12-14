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
	"slices"
	"strconv"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/document"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/fio"
)

func execute(ctx context.Context, dir string, m *measurement.Manifest, s *Status, resume []string) error {
	summary := measurement.Summary{
		Schema: m.Schema,
		ID:     m.ID,
	}
	update := func(phase string) error {
		s.Phase = phase
		s.Updated = time.Now()
		return measurement.Save(filepath.Join(dir, "status.json"), s)
	}
	if len(resume) == 0 {
		diskDir := m.Plan.Environment.WorkDir
		if prefix := fio.DirectoryPrefix(m.Plan); m.Plan.Method == config.MethodFio && prefix != "" {
			diskDir = filepath.Join(prefix, "fio")
		}
		m.Hardware, m.Software = host.Inventory(ctx, diskDir)
	}
	if m.Software == nil {
		m.Software = make(map[string]string)
	}
	if m.Resources == nil {
		m.Resources = make(map[string]string)
	}

	rec := &measurement.Archive{
		Dir:      dir,
		Manifest: m,
	}
	session := &session{Archive: rec}
	var ledger *measurement.RetestLog
	work := func() error {
		if err := update("preflight"); err != nil {
			return err
		}
		if len(resume) > 0 {
			initial, err := initialMeasurements(dir, m, false)
			if err != nil {
				return err
			}
			summary = *initial
			ledger, err = measurement.LoadRetests(dir, m)
			if err != nil {
				return err
			}
			s.Completed = len(m.Plan.Combinations) - len(m.Skipped)
			s.ValidPairs = summary.ValidPairs
		}
		if ledger != nil && ledger.Complete() {
			return nil
		}
		originalSkipped := m.Skipped
		prepErr := session.Prepare(ctx)
		currentSkipped := m.Skipped
		if ledger != nil {
			m.Skipped = originalSkipped
		}
		if prepErr != nil {
			return prepErr
		}
		s.Skipped = len(m.Skipped)
		run := measurementRun{
			rec:     rec,
			status:  s,
			session: session,
			update:  update,
			skipped: currentSkipped,
		}
		if ledger == nil {
			for i := range m.Plan.Combinations {
				if _, skip := m.Skipped[i+1]; skip {
					continue
				}
				if err := run.measureCase(ctx, i+1, &summary, ""); err != nil {
					return err
				}
				s.Completed++
			}
			var err error
			ledger, err = measurement.PlanRetests(m, &summary, *m.Plan.Retest)
			if err != nil {
				return err
			}
			if err = saveLedger(dir, ledger); err != nil {
				return err
			}
		}
		return run.retest(ctx, ledger, resume)
	}
	runErr := work()
	if ledger != nil {
		runErr = errors.Join(runErr, mergeAccepted(dir, m, &summary, ledger))
	}
	s.PlannedPairs = (len(m.Plan.Combinations) - len(m.Skipped)) * m.Plan.Rounds
	for _, n := range summary.CaseRounds {
		s.PlannedPairs += n - m.Plan.Rounds
	}
	s.ValidPairs = summary.ValidPairs
	failedPhase := s.Phase
	stageErr := update("cleanup")
	rec.Case = s.Case
	rec.Attempt = ""
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cleanupCancel()
	cleanErr := errors.Join(execution.Cleanup(cleanupCtx, rec), execution.CleanupContainers(cleanupCtx, rec), cleanupData(cleanupCtx, m))
	s.Cleanup = cleanupDone
	if cleanErr != nil {
		s.Cleanup = cleanErr.Error()
	}
	summary.Cleanup = s.Cleanup
	err := errors.Join(runErr, stageErr, cleanErr)
	if err != nil {
		summary.Error = err.Error()
	}
	writeErr := errors.Join(measurement.Save(filepath.Join(dir, "manifest.json"), m), measurement.Save(filepath.Join(dir, "result.json"), &summary))
	if writeErr == nil && err == nil && summary.Retest != nil && summary.Retest.Complete() {
		rec.Summary = &summary
		writeErr = document.Export(rec, dir, nil)
	}
	err = errors.Join(err, writeErr)
	s.State = "completed"
	if err == nil && summary.Retest != nil && !summary.Retest.Complete() {
		s.State = "pending"
	}
	phase := "done"
	if s.State == "pending" {
		phase = "retests pending"
	}
	if err != nil {
		s.State = "failed"
		s.Error = err.Error()
		phase = failedPhase
		if runErr == nil {
			phase = "cleanup or report export"
		}
	}
	return errors.Join(err, update(phase))
}

type measurementRun struct {
	rec     *measurement.Archive
	status  *Status
	session *session
	skipped map[int]string
	update  func(string) error
}

func (r *measurementRun) retest(ctx context.Context, l *measurement.RetestLog, selection []string) error {
	for i := range l.Cases {
		c := &l.Cases[i]
		if len(selection) > 0 && selection[0] != "all" && !slices.Contains(selection, strconv.Itoa(c.ID)) {
			continue
		}
		if state := c.State(l.Policy.MaxRounds); state == "passed" || state == "exhausted" {
			continue
		}
		if reason := r.skipped[c.ID]; reason != "" {
			return fmt.Errorf("cannot retest case %d: %s", c.ID, measurement.DiagnosticLabel(reason))
		}
		for len(c.Attempts) < l.Policy.MaxRounds {
			a := measurement.Attempt{
				Schema: measurement.SchemaVersion,
				State:  "running",
				Raw:    measurement.AttemptPath(c.ID, len(c.Attempts)+1),
			}
			c.Attempts = append(c.Attempts, a)
			if err := saveLedger(r.rec.Dir, l); err != nil {
				return err
			}
			var batch measurement.Summary
			err := r.measureCase(ctx, c.ID, &batch, a.Raw)
			if checkErr := finishAttempt(r.rec.Manifest, l, c.ID, &a, &batch, err); checkErr != nil {
				return errors.Join(err, checkErr)
			}
			c.Attempts[len(c.Attempts)-1] = a
			if saveErr := saveLedger(r.rec.Dir, l); saveErr != nil {
				return errors.Join(err, saveErr)
			}
			if err != nil {
				return fmt.Errorf("retest case %d: %w", c.ID, err)
			}
			if a.State == "passed" {
				break
			}
		}
		if c.State(l.Policy.MaxRounds) == "exhausted" {
			return fmt.Errorf("case %d: retest limit reached (%d/%d), see %s", c.ID, len(c.Attempts), l.Policy.MaxRounds, measurement.RetestFile)
		}
	}
	for _, c := range l.Cases {
		if c.State(l.Policy.MaxRounds) == "exhausted" {
			return fmt.Errorf("case %d: retest limit reached", c.ID)
		}
	}
	return nil
}

func (r *measurementRun) measureCase(ctx context.Context, id int, summary *measurement.Summary, attempt string) error {
	m, s := r.rec.Manifest, r.status
	s.Case = id
	r.rec.Case = id
	r.rec.Attempt = attempt
	s.CaseLabel = m.Plan.Combinations[id-1].Description()
	update := r.update
	raw := attempt
	if attempt == "" {
		raw = "raw"
		if s.Cases > 1 {
			raw = fmt.Sprintf("raw/case-%03d", id)
		}
	} else {
		update = func(phase string) error { return r.update("retest " + filepath.Base(attempt) + " / " + phase) }
	}
	if err := os.MkdirAll(filepath.Join(r.rec.Dir, raw), 0700); err != nil {
		return err
	}
	journal := filepath.Join(r.rec.Dir, attempt, "samples.jsonl")

	for index := range m.Plan.Rounds {
		round := index + 1
		order := [2]string{"baseline", "candidate"}
		candidateFirst := round%2 == 0
		if attempt != "" {
			candidateFirst = round%2 == 1
		}
		if candidateFirst {
			order[0], order[1] = order[1], order[0]
		}
		s.Round = round
		var first measurement.Sample
		var diffs []measurement.Difference
		for i, group := range order {
			s.Group = group
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := update("group preflight"); err != nil {
				return err
			}
			sample := measurement.Sample{
				Case:    s.Case,
				Round:   round,
				Group:   group,
				Started: time.Now(),
				Raw:     filepath.Join(raw, fmt.Sprintf("%03d-%s", round, group)),
			}
			err := r.session.Measure(ctx, &sample, update)
			sample.Finished = time.Now()
			if err == nil && sample.InvalidReason == "" {
				sample.Metrics, err = m.Description.Normalize(sample.Metrics, false)
				if err == nil && len(sample.Diagnostics) > 0 {
					sample.Diagnostics, err = m.Description.Normalize(sample.Diagnostics, true)
				}
			}
			if err == nil && sample.InvalidReason == "" {
				for _, definition := range m.Description.Definitions {
					if definition.Diagnostic || definition.Key.Series != "" && !measurement.SeriesPresent(sample.Metrics, definition.Key.Program, definition.Key.Series) {
						continue
					}
					if _, exists := sample.Metrics[definition.Key.String()]; !exists {
						sample.Missing = append(sample.Missing, measurement.Absence{
							Key:    definition.Key,
							Reason: "工具输出未提供该指标；该指标不参与本轮配对",
						})
					}
				}
			}

			if err != nil || sample.InvalidReason != "" {
				if err != nil {
					sample.Error = err.Error()
				}
				sample.Metrics = nil
				sample.Diagnostics = nil
			}
			if i == 0 {
				first = sample
			} else if err == nil && first.InvalidReason == "" && sample.InvalidReason == "" {
				var compareErr error
				diffs, compareErr = measurement.Compare(first, sample, m.Description)
				if compareErr != nil {
					sample.InvalidReason = compareErr.Error()
				}
			}
			summary.Samples = append(summary.Samples, sample)
			saveErr := measurement.Append(journal, sample)
			if err != nil || saveErr != nil {
				return errors.Join(err, saveErr)
			}
		}
		if len(diffs) > 0 {
			summary.Differences = append(summary.Differences, diffs...)
			summary.ValidPairs++
		}
		if attempt == "" {
			s.ValidPairs = summary.ValidPairs
		}
	}
	return nil
}
