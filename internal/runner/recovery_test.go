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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func TestRestoreReport(t *testing.T) {
	dir := t.TempDir()
	m := measurement.Manifest{
		Schema:  measurement.SchemaVersion,
		ID:      filepath.Base(dir),
		Started: time.Now(),
		Plan: config.Plan{
			Name:   "iotracing",
			Method: config.MethodFio,
			Tools:  map[string]config.ToolIdentity{"fio": {Kind: config.ToolFio, AdapterVersion: 1}},
			Rounds: 3,
		},
	}
	m.Description = &measurement.Description{Version: 1, Layout: "fio", Title: "I/O recovery", Definitions: []measurement.Definition{{Key: measurement.MetricKey{Program: "fio", ID: "iops", Series: "read"}, RawName: "read IOPS", Selector: "iops", Label: "IOPS", Unit: "IOPS", Meaning: "completed I/O per second", Direction: "higher"}}}
	log := filepath.Join(dir, "samples.jsonl")
	for _, s := range []measurement.Sample{
		{
			Case:    1,
			Round:   1,
			Group:   "baseline",
			Metrics: map[string]float64{"read IOPS": 10},
		},
		{
			Case:    1,
			Round:   1,
			Group:   "candidate",
			Metrics: map[string]float64{"read IOPS": 9},
		},
		{
			Case:    1,
			Round:   2,
			Group:   "candidate",
			Metrics: map[string]float64{"read IOPS": 12},
		},
	} {
		s.Metrics, _ = m.Description.Normalize(s.Metrics, false)
		if err := measurement.Append(log, s); err != nil {
			t.Fatal(err)
		}
	}
	s := Status{
		State: "interrupted",
		Phase: "fio 正式采样",
	}
	if err := restoreReport(dir, &m, &s); err != nil {
		t.Fatal(err)
	}
	var summary measurement.Summary
	if err := measurement.Load(filepath.Join(dir, "result.json"), &summary); err != nil {
		t.Fatal(err)
	}
	if s.ValidPairs != 1 || len(summary.Samples) != 3 || summary.Differences[0].Delta != -1 || summary.Error == "" {
		t.Fatalf("bad recovery: %+v", summary)
	}
	if _, err := os.Stat(filepath.Join(dir, "report.md")); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverMatrixBetweenGroups(t *testing.T) {
	dir := t.TempDir()
	m := measurement.Manifest{
		ID:     filepath.Base(dir),
		Schema: measurement.SchemaVersion,
		Plan: config.Plan{
			Name:   "iotracing",
			Method: config.MethodFio,
			Tools:  map[string]config.ToolIdentity{"fio": {Kind: config.ToolFio, AdapterVersion: 1}},
			Rounds: 1,
			Cases: []config.IOCase{
				{
					Mode:  "read",
					Block: "4k",
					Depth: 1,
					Jobs:  1,
				},
				{
					Mode:  "write",
					Block: "16k",
					Depth: 1,
					Jobs:  1,
				},
			},
		},
	}
	m.Description = &measurement.Description{Version: 1, Layout: "fio", Title: "I/O recovery", Definitions: []measurement.Definition{
		{Key: measurement.MetricKey{Program: "fio", ID: "iops", Series: "read"}, RawName: "read IOPS", Selector: "iops", Label: "IOPS", Unit: "IOPS", Meaning: "completed I/O per second", Direction: "higher"},
		{Key: measurement.MetricKey{Program: "fio", ID: "iops", Series: "write"}, RawName: "write IOPS", Selector: "iops", Label: "IOPS", Unit: "IOPS", Meaning: "completed I/O per second", Direction: "higher"},
	}}

	for _, s := range []measurement.Sample{
		{
			Case:    1,
			Round:   1,
			Group:   "baseline",
			Metrics: map[string]float64{"read IOPS": 10},
		},
		{
			Case:    1,
			Round:   1,
			Group:   "candidate",
			Metrics: map[string]float64{"read IOPS": 8},
		},
		{
			Case:    2,
			Round:   1,
			Group:   "baseline",
			Metrics: map[string]float64{"write IOPS": 20},
		},
	} {
		s.Metrics, _ = m.Description.Normalize(s.Metrics, false)
		if err := measurement.Append(filepath.Join(dir, "samples.jsonl"), s); err != nil {
			t.Fatal(err)
		}
	}
	status := Status{
		Case:  2,
		Cases: 2,
		Phase: "fio 正式采样",
	}
	if err := restoreReport(dir, &m, &status); err != nil {
		t.Fatal(err)
	}
	var summary measurement.Summary
	if err := measurement.Load(filepath.Join(dir, "result.json"), &summary); err != nil {
		t.Fatal(err)
	}
	if status.Completed != 1 || status.ValidPairs != 1 || len(summary.Differences) != 1 || summary.Differences[0].Case != 1 {
		t.Fatalf("recovered unrelated combinations: %+v", summary)
	}
}
