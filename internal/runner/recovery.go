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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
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
	if previous.State == "completed" || previous.State == "failed" && previous.Cleanup == "已清理" {
		return nil
	}
	if previous.State == "running" {
		return fmt.Errorf("previous worker still active at %s", dir)
	}
	var m measurement.Manifest
	if err = measurement.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return err
	}
	if m.ID != previous.ID {
		return errors.New("mismatched previous manifest")
	}
	if m.Schema != measurement.SchemaVersion || m.Plan.Method == config.MethodUnknown || m.Description == nil {
		return fmt.Errorf("unsupported or incomplete runtime archive schema %d", m.Schema)
	}

	if m.Directory != "" && m.Directory != dir {
		return fmt.Errorf("copied archive cannot recover original resources")
	}
	rec := &measurement.Archive{
		Dir:      dir,
		Manifest: &m,
	}
	err = errors.Join(execution.Cleanup(ctx, rec), execution.CleanupContainers(ctx, rec))
	err = errors.Join(err, cleanupData(ctx, &m))
	if err != nil {
		return fmt.Errorf("recover previous run %s: %w", dir, err)
	}
	if err = restoreReport(dir, &m, &previous); err != nil {
		return err
	}
	previous.Cleanup = "已恢复清理"
	previous.Updated = time.Now()
	return measurement.Save(filepath.Join(dir, "status.json"), &previous)
}

// Reconstruct completed pairs after a worker was terminated between samples.
func restoreReport(dir string, m *measurement.Manifest, status *Status) error {
	s := measurement.Summary{
		Schema:  m.Schema,
		ID:      m.ID,
		Cleanup: "已恢复清理",
		Error:   status.Error,
	}
	if s.Error == "" {
		s.Error = "执行进程在「" + status.Phase + "」阶段中断"
	}
	f, err := os.Open(filepath.Join(dir, "samples.jsonl"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pending := map[[2]int]map[string]measurement.Sample{}
	if err == nil {
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			var sample measurement.Sample
			if err = json.Unmarshal(scanner.Bytes(), &sample); err != nil {
				s.Error += fmt.Sprintf("；采样日志尾部不完整 (%v)", err)
				break
			}
			s.Samples = append(s.Samples, sample)
			key := [2]int{sample.Case, sample.Round}
			if pending[key] == nil {
				pending[key] = map[string]measurement.Sample{}
			}
			if _, exists := pending[key][sample.Group]; exists {
				s.Error += "；重复组别样本"
				continue
			}
			pending[key][sample.Group] = sample
			if len(pending[key]) != 2 {
				continue
			}
			pair, err := measurement.Compare(pending[key]["baseline"], pending[key]["candidate"], m.Description)
			if err != nil {
				s.Error += "；" + err.Error()
				continue
			}

			s.ValidPairs++
			s.Differences = append(s.Differences, pair...)
		}
		if err = scanner.Err(); err != nil {
			return err
		}
	}
	status.ValidPairs = s.ValidPairs
	if m.Plan.Rounds > 0 {
		status.Completed = s.ValidPairs / m.Plan.Rounds
	}
	status.Skipped = len(m.Skipped)
	status.Error = s.Error
	if err = measurement.Save(filepath.Join(dir, "manifest.json"), m); err != nil {
		return err
	}
	if err = measurement.Save(filepath.Join(dir, "result.json"), &s); err != nil {
		return err
	}
	archive, err := measurement.Open(dir)
	if err != nil {
		return err
	}
	return document.Export(archive, dir, nil)
}
