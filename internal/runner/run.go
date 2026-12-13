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

	"github.com/huatuo-ai/sys-benchmark/internal/command"
	"github.com/huatuo-ai/sys-benchmark/internal/container"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/impact"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

func execute(ctx context.Context, dir string, m *result.Manifest, s *Status, scenario Scenario, resume []string) error {
	summary := result.Summary{
		Schema: m.Schema,
		ID:     m.ID,
	}
	update := func(phase string) error {
		s.Phase = phase
		s.Updated = time.Now()
		return result.Save(filepath.Join(dir, "status.json"), s)
	}
	if len(resume) == 0 {
		m.Hardware, m.Software = host.Inventory(ctx, m.Plan.Environment.WorkDir)
		m.Resources = map[string]string{}
	}

	rec := &result.Recorder{
		Dir:      dir,
		Manifest: m,
	}
	session := scenario.Open(rec)
	var ledger *result.RetestLog
	work := func() error {
		if err := update("环境预检"); err != nil {
			return err
		}
		if len(resume) > 0 {
			initial, err := initialMeasurements(dir, m, false)
			if err != nil {
				return err
			}
			summary = *initial
			ledger, err = result.LoadRetests(dir, m)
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
			ledger, err = impact.PlanRetests(m, &summary, *m.Plan.Retest)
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
	stageErr := update("资源清理")
	rec.Case = s.Case
	rec.Attempt = ""
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cleanupCancel()
	cleanErr := errors.Join(command.Cleanup(cleanupCtx, rec), container.Cleanup(cleanupCtx, rec))
	if scenario.Cleanup != nil {
		cleanErr = errors.Join(cleanErr, scenario.Cleanup(cleanupCtx, m))
	}
	s.Cleanup = "已清理"
	if cleanErr != nil {
		s.Cleanup = cleanErr.Error()
	}
	summary.Cleanup = s.Cleanup
	err := errors.Join(runErr, stageErr, cleanErr)
	if err != nil {
		summary.Error = err.Error()
	}
	writeErr := errors.Join(result.Save(filepath.Join(dir, "manifest.json"), m), result.Save(filepath.Join(dir, "result.json"), &summary))
	if writeErr == nil && err == nil && summary.Retest != nil && summary.Retest.Complete() {
		writeErr = impact.Save(dir, dir, nil, m, &summary)
	}
	err = errors.Join(err, writeErr)
	s.State = "completed"
	if err == nil && summary.Retest != nil && !summary.Retest.Complete() {
		s.State = "pending"
	}
	phase := "完成"
	if s.State == "pending" {
		phase = "仍有待复核组合"
	}
	if err != nil {
		s.State = "failed"
		s.Error = err.Error()
		phase = failedPhase
		if runErr == nil {
			phase = "清理或报告归档"
		}
	}
	return errors.Join(err, update(phase))
}

type measurementRun struct {
	rec     *result.Recorder
	status  *Status
	session Session
	skipped map[int]string
	update  func(string) error
}

func (r *measurementRun) retest(ctx context.Context, l *result.RetestLog, selection []string) error {
	for i := range l.Cases {
		c := &l.Cases[i]
		if len(selection) > 0 && selection[0] != "all" && !slices.Contains(selection, strconv.Itoa(c.ID)) {
			continue
		}
		if state := c.State(l.Policy.MaxRounds); state == "passed" || state == "exhausted" {
			continue
		}
		if reason := r.skipped[c.ID]; reason != "" {
			return fmt.Errorf("复核组合 %d 当前环境不可用: %s", c.ID, reason)
		}
		for len(c.Attempts) < l.Policy.MaxRounds {
			a := result.Attempt{
				State: "running",
				Raw:   result.AttemptPath(c.ID, len(c.Attempts)+1),
			}
			c.Attempts = append(c.Attempts, a)
			if err := saveLedger(r.rec.Dir, l); err != nil {
				return err
			}
			var batch result.Summary
			err := r.measureCase(ctx, c.ID, &batch, a.Raw)
			if checkErr := finishAttempt(r.rec.Manifest, l, c.ID, &a, &batch, err); checkErr != nil {
				return errors.Join(err, checkErr)
			}
			c.Attempts[len(c.Attempts)-1] = a
			if saveErr := saveLedger(r.rec.Dir, l); saveErr != nil {
				return errors.Join(err, saveErr)
			}
			if err != nil {
				return fmt.Errorf("复核组合 %d: %w", c.ID, err)
			}
			if a.State == "passed" {
				break
			}
		}
		if c.State(l.Policy.MaxRounds) == "exhausted" {
			return fmt.Errorf("组合 %d 复测次数耗尽（%d/%d），详见 %s", c.ID, len(c.Attempts), l.Policy.MaxRounds, result.RetestFile)
		}
	}
	for _, c := range l.Cases {
		if c.State(l.Policy.MaxRounds) == "exhausted" {
			return fmt.Errorf("组合 %d 复测次数耗尽", c.ID)
		}
	}
	return nil
}

func (r *measurementRun) measureCase(ctx context.Context, id int, summary *result.Summary, attempt string) error {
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
		update = func(phase string) error { return r.update("复核 " + filepath.Base(attempt) + " · " + phase) }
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
		var first result.Sample
		var diffs []result.Difference
		for i, group := range order {
			s.Group = group
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := update("组别预检"); err != nil {
				return err
			}
			sample := result.Sample{
				Case:    s.Case,
				Round:   round,
				Group:   group,
				Started: time.Now(),
				Raw:     filepath.Join(raw, fmt.Sprintf("%03d-%s", round, group)),
			}
			err := r.session.Measure(ctx, &sample, update)
			sample.Finished = time.Now()
			if err != nil {
				sample.Error = err.Error()
			}
			if i == 0 {
				first = sample
			} else if err == nil && first.InvalidReason == "" && sample.InvalidReason == "" {
				var compareErr error
				diffs, compareErr = result.Compare(first, sample)
				if compareErr != nil {
					sample.InvalidReason = compareErr.Error()
				}
			}
			summary.Samples = append(summary.Samples, sample)
			saveErr := result.Append(journal, sample)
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
