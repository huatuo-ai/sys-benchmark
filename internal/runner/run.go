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
	"path/filepath"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/document"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func execute(ctx context.Context, dir string, m *measurement.Manifest, s *Status) error {
	summary := measurement.Summary{
		Schema: measurement.SchemaVersion,
		ID:     m.ID,
	}
	update := func(phase string) error {
		s.Phase = phase
		s.Updated = time.Now()
		return measurement.Save(filepath.Join(dir, "status.json"), s)
	}
	m.Hardware, m.Software = host.Inventory(ctx, m.Plan.Environment.WorkDir)
	m.Resources = map[string]string{}
	rec := &measurement.Archive{
		Dir:      dir,
		Manifest: m,
	}
	session := &session{Archive: rec}
	work := func() error {
		if err := update("环境预检"); err != nil {
			return err
		}
		if err := session.Prepare(ctx); err != nil {
			return err
		}
		s.Skipped = len(m.Skipped)
		for i := range max(1, len(m.Plan.Combinations)) {
			if len(m.Plan.Combinations) > 0 {
				if _, skip := m.Skipped[i+1]; skip {
					continue
				}
				s.Case = i + 1
				s.CaseLabel = m.Plan.Combinations[i].Description()

			}
			rec.Case = s.Case
			if err := runRounds(ctx, m, s, session, &summary, dir, update); err != nil {
				return err
			}
			s.Completed++
		}

		return nil
	}
	runErr := work()
	failedPhase := s.Phase
	stageErr := update("资源清理")
	rec.Case = s.Case
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cleanupCancel()
	cleanErr := errors.Join(execution.Cleanup(cleanupCtx, rec), execution.CleanupContainers(cleanupCtx, rec))
	cleanErr = errors.Join(cleanErr, cleanupData(cleanupCtx, m))
	s.Cleanup = "已清理"
	if cleanErr != nil {
		s.Cleanup = cleanErr.Error()
	}
	summary.Cleanup = s.Cleanup
	err := errors.Join(runErr, stageErr, cleanErr)
	if err != nil {
		summary.Error = err.Error()
	}
	writeErr := errors.Join(measurement.Save(filepath.Join(dir, "manifest.json"), m), measurement.Save(filepath.Join(dir, "result.json"), &summary))
	if writeErr == nil {
		archive, openErr := measurement.Open(dir)
		if openErr != nil {
			writeErr = openErr
		} else {
			writeErr = document.Export(archive, dir, nil)
		}
	}
	err = errors.Join(err, writeErr)
	s.State = "completed"
	phase := "完成"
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

func runRounds(ctx context.Context, m *measurement.Manifest, s *Status, session *session, summary *measurement.Summary, dir string, update func(string) error) error {
	for index := range m.Plan.Rounds {
		round := index + 1
		order := [2]string{"baseline", "candidate"}
		if round%2 == 0 {
			order[0], order[1] = order[1], order[0]
		}
		s.Round = round
		var pair [2]measurement.Sample
		for i, group := range order {
			s.Group = group
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := update("组别预检"); err != nil {
				return err
			}
			sample := measurement.Sample{
				Case:    s.Case,
				Round:   round,
				Group:   group,
				Started: time.Now(),
				Raw:     fmt.Sprintf("raw/%03d-%s", round, group),
			}
			if s.Cases > 1 {
				sample.Raw = fmt.Sprintf("raw/case-%03d/%03d-%s", s.Case, round, group)
			}
			err := session.Measure(ctx, &sample, update)
			sample.Finished = time.Now()
			if err == nil && m.Description != nil {
				sample.Metrics, err = m.Description.Normalize(sample.Metrics, false)
				if err == nil && len(sample.Diagnostics) > 0 {
					sample.Diagnostics, err = m.Description.Normalize(sample.Diagnostics, true)
				}
			}
			if err == nil && m.Description != nil {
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

			if err != nil {
				sample.Error = err.Error()
				sample.Metrics = nil
				sample.Diagnostics = nil
			}
			pair[i] = sample
			summary.Samples = append(summary.Samples, sample)
			saveErr := measurement.Append(filepath.Join(dir, "samples.jsonl"), sample)
			if err != nil || saveErr != nil {
				return errors.Join(err, saveErr)
			}
		}
		diffs, err := measurement.Compare(pair[0], pair[1], m.Description)
		if err != nil {
			return err
		}
		summary.Differences = append(summary.Differences, diffs...)
		summary.ValidPairs++
		s.ValidPairs = summary.ValidPairs
	}
	return nil
}
