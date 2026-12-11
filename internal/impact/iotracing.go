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

package impact

import (
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func iotracingChartRules() chartRules {
	rules := chartRules{
		figureTitle: "Effect of iotracing on fio I/O Performance",
		legendNote:  "QD = queue depth per job (fio iodepth).",
		dimensions: []dimension{
			{
				key:   "mode",
				label: "I/O mode",
				kind:  dimensionCategory,
			},
			{
				key:   "block_size",
				label: "Block Size",
				kind:  dimensionBytes,
			},
			{
				key:   "jobs",
				label: "Job Count",
				kind:  dimensionCount,
			},
			{
				key:   "queue_depth",
				label: "Queue Depth per Job",
				kind:  dimensionCount,
			},
		},
		baselineLabel:  "Baseline (fio only)",
		candidateLabel: "With iotracing",
	}
	for _, d := range rules.dimensions {
		if d.kind != dimensionCategory {
			rules.defaults.Charts = append(rules.defaults.Charts, config.ChartSpec{
				XAxis:   d.key,
				Metrics: []string{"throughput", "iops", "p99"},
				Layout:  config.LayoutPanels,
			})
		}
	}
	for _, direction := range []string{"read", "write", "trim"} {
		for _, m := range []metric{
			{
				selector:    "throughput",
				archiveName: "MiB/s",
				label:       "Throughput",
				unit:        "MiB/s",
			},
			{
				selector:    "iops",
				archiveName: "IOPS",
				label:       "IOPS",
				unit:        "IOPS",
			},
			{
				selector:    "p99",
				archiveName: "clat P99 ms",
				label:       "P99",
				unit:        "ms",
			},
		} {
			m.direction = direction
			m.archiveName = direction + " " + m.archiveName
			rules.metrics = append(rules.metrics, m)
		}
	}
	return rules
}

// Include unmeasured fio directions when the workload planned them, so that
// skipped cases and a missing latency percentile retain their place on the axis.
func (m metric) appliesTo(row *caseComparison) bool {
	if m.direction == "" || row.byArchiveMetric[m.archiveName] != nil {
		return true
	}

	mode, _, _ := strings.Cut(row.io.Mode, ":")
	mode = strings.TrimPrefix(mode, "rand")
	switch mode {
	case "read", "write", "trim":
		return mode == m.direction
	case "rw", "readwrite":
		return m.direction == "read" || m.direction == "write"
	case "trimwrite":
		return m.direction == "trim" || m.direction == "write"
	}

	return row.byArchiveMetric[m.direction+" IOPS"] != nil
}

func ioConditions(c config.IOCase) map[string]dimensionValue {
	// Legacy free-form fio block sizes can still identify a case for other axes.
	block, _ := (dimension{kind: dimensionBytes}).parse(c.Block)

	depth, jobs := uint64(c.Depth), uint64(c.Jobs)
	return map[string]dimensionValue{
		"mode":       {label: c.Mode},
		"block_size": block,
		"jobs": {
			label:  strconv.Itoa(c.Jobs),
			number: &jobs,
		},
		"queue_depth": {
			label:  strconv.Itoa(c.Depth),
			number: &depth,
		},
	}
}

func panelIdentity(row *caseComparison, dimensions []dimension, xAxis string, m metric) (string, string) {
	var parts, conditions []string
	var title string
	for _, d := range dimensions {
		if d.key == xAxis {
			continue
		}

		value := row.conditions[d.key]
		parts = append(parts, strconv.Quote(value.canonical()))
		switch d.key {
		case "mode":
			title = fioModeLabel(value.label)
		case "block_size":
			conditions = append(conditions, value.label)
		case "jobs":
			jobs := value.label + " Jobs"
			if value.label == "1" {
				jobs = "1 Job"
			}
			conditions = append(conditions, jobs)
		case "queue_depth":
			conditions = append(conditions, "QD "+value.label)
		default:
			conditions = append(conditions, d.label+" "+value.label)
		}
	}

	mode, _, _ := strings.Cut(row.io.Mode, ":")
	if m.direction != "" && m.direction != strings.TrimPrefix(mode, "rand") {
		title += " (" + m.direction + ")"
	}
	if len(conditions) > 0 {
		title += " (" + strings.Join(conditions, ", ") + ")"
	}

	return strings.Join(parts, "/") + ":" + m.direction, title
}

func fioModeLabel(mode string) string {
	switch mode {
	case "read":
		return "Sequential Read"
	case "write":
		return "Sequential Write"
	case "randread":
		return "Random Read"
	case "randwrite":
		return "Random Write"
	case "rw", "readwrite":
		return "Sequential Mixed I/O"
	case "randrw":
		return "Random Mixed I/O"
	}
	return mode
}
