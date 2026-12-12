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

package document

import (
	"bytes"
	"strings"
	"testing"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func TestPairedMeansByCase(t *testing.T) {
	m := measurement.Manifest{
		Plan: config.Plan{
			Name:   "iotracing",
			Method: config.MethodFio,
			Rounds: 2,
			Cases: []config.IOCase{
				{
					Mode:  "read",
					Block: "4k",
					Depth: 1,
					Jobs:  1,
				},
				{
					Mode:  "read",
					Block: "16k",
					Depth: 1,
					Jobs:  1,
				},
				{
					Mode:  "randread",
					Block: "4k",
					Depth: 1,
					Jobs:  32,
				},
			},
		},
		Skipped: map[int]string{3: "CPU 数不足"},
	}
	s := measurement.Summary{
		Differences: []measurement.Difference{
			{
				Case:      1,
				Round:     1,
				Metric:    "read MiB/s",
				Baseline:  10,
				Candidate: 5,
			},
			{
				Case:      1,
				Round:     2,
				Metric:    "read MiB/s",
				Baseline:  90,
				Candidate: 105,
			},
			{
				Case:      2,
				Round:     1,
				Metric:    "read MiB/s",
				Baseline:  0,
				Candidate: 12,
			},
		},
	}
	description := chartDescription(m.Plan)
	m.Description = &description
	for i := range s.Differences {
		for _, definition := range description.Definitions {
			if s.Differences[i].Metric == definition.RawName {
				s.Differences[i].Metric = definition.Key.String()
				break
			}
		}
	}

	var buf bytes.Buffer
	data, err := buildRunComparison(&m, &s)
	if err != nil {
		t.Fatal(err)
	}
	rules := rulesForDescription(description)
	analysisTables(&buf, &m, &s, data, &rules)
	for _, want := range []string{"+10.00%", "基线为零", "跳过（CPU 数不足）", "未计划", "基线测试 | iotracing测试"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestIOMetricLabels(t *testing.T) {
	for _, tc := range []struct {
		mode, metric, wantMode, wantMetric string
	}{
		{"read", "read IOPS", "顺序读", "IOPS"},
		{"randread", "read MiB/s", "随机读", "MiB/s"},
		{"randwrite", "write clat P99 ms", "随机写", "P99（ms）"},
		{"randrw", "read IOPS", "randrw（读）", "IOPS"},
		{"randrw", "write IOPS", "randrw（写）", "IOPS"},
		{"trimwrite", "trim clat P99 ms", "trimwrite（TRIM）", "P99（ms）"},
		{"read", "custom metric", "顺序读", "custom metric"},
	} {
		t.Run(tc.mode+"/"+tc.metric, func(t *testing.T) {
			mode, metric := ioLabels(tc.mode, tc.metric)
			if mode != tc.wantMode || metric != tc.wantMetric {
				t.Errorf("got (%q, %q), want (%q, %q)", mode, metric, tc.wantMode, tc.wantMetric)
			}
		})
	}
}
