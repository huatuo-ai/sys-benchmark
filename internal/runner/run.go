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

	"github.com/huatuo-ai/sys-benchmark/internal/command"
	"github.com/huatuo-ai/sys-benchmark/internal/container"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/impact"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

func execute(ctx context.Context, dir string, m *result.Manifest, s *Status, scenario Scenario) error {
	summary := result.Summary{
		Schema: result.SchemaVersion,
		ID:     m.ID,
	}
	update := func(phase string) error {
		s.Phase = phase
		s.Updated = time.Now()
		return result.Save(filepath.Join(dir, "status.json"), s)
	}
	m.Hardware, m.Software = host.Inventory(ctx, m.Plan.Environment.WorkDir)
	m.Resources = map[string]string{}
	rec := &result.Recorder{
		Dir:      dir,
		Manifest: m,
	}
	session := scenario.Open(rec)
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
	if writeErr == nil {
		writeErr = impact.Save(dir, dir, nil)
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

func runRounds(ctx context.Context, m *result.Manifest, s *Status, session Session, summary *result.Summary, dir string, update func(string) error) error {
	for index := range m.Plan.Rounds {
		round := index + 1
		order := [2]string{"baseline", "candidate"}
		if round%2 == 0 {
			order[0], order[1] = order[1], order[0]
		}
		s.Round = round
		var pair [2]result.Sample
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
				Raw:     fmt.Sprintf("raw/%03d-%s", round, group),
			}
			if s.Cases > 1 {
				sample.Raw = fmt.Sprintf("raw/case-%03d/%03d-%s", s.Case, round, group)
			}
			err := session.Measure(ctx, &sample, update)
			sample.Finished = time.Now()
			if err != nil {
				sample.Error = err.Error()
			}
			pair[i] = sample
			summary.Samples = append(summary.Samples, sample)
			saveErr := result.Append(filepath.Join(dir, "samples.jsonl"), sample)
			if err != nil || saveErr != nil {
				return errors.Join(err, saveErr)
			}
		}
		if pair[0].InvalidReason != "" || pair[1].InvalidReason != "" {
			continue
		}
		diffs, err := result.Compare(pair[0], pair[1])
		if err != nil {
			return err
		}
		summary.Differences = append(summary.Differences, diffs...)
		summary.ValidPairs++
		s.ValidPairs = summary.ValidPairs
	}
	return nil
}
