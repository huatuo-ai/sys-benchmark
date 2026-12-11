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
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"slices"
	"strings"
)

func cpuRules(name string) chartRules {
	rules := cpuChartRules
	rules.metrics = slices.Clone(cpuChartRules.metrics)
	if name == "cpu.scheduler" {
		rules.figureTitle = "Effect of Scheduler Observation on Redis Performance"
		return rules
	}
	if name == "cpu.profiler" {
		return rules
	}
	kind := strings.TrimPrefix(name, "cpu.profiler.")
	rules.metrics[0].archiveName = "throughput ops/s"
	rules.metrics[0].label = kind + " throughput"
	rules.metrics[1].archiveName = "P99 ms"
	if kind == "flink" {
		rules.metrics[0].unit = "rows/s"
		rules.metrics = append(rules.metrics[:1], rules.metrics[2:]...)
		rules.defaults = config.ChartConfig{Charts: []config.ChartSpec{{XAxis: "round", Metrics: []string{"throughput", "cpu"}, Layout: config.LayoutPanels}}}
	} else if kind == "ray" {
		rules.metrics[0].unit = "tasks/s"
	} else if kind == "nats" {
		rules.metrics[0].unit = "messages/s"
	}
	return rules
}

var cpuChartRules = chartRules{
	figureTitle: "Effect of CPU Profiling on Application Performance",
	dimensions: []dimension{
		{key: "mode", label: "CPU mode", kind: dimensionCategory},
		{key: "language", label: "Language", kind: dimensionCategory},
		{key: "frequency", label: "Frequency", kind: dimensionCount},
	},
	metrics: []metric{
		{selector: "throughput", archiveName: "Redis ops/s", label: "Redis throughput", unit: "ops/s"},
		{selector: "p99", archiveName: "Redis P99 ms", label: "P99 latency", unit: "ms"},
		{selector: "cpu", archiveName: "business CPU cores", label: "Business CPU", unit: "cores"},
		{selector: "host_cpu", archiveName: "host CPU cores", label: "Host CPU", unit: "cores"},
		{selector: "rss", archiveName: "business peak RSS MiB", label: "Business RSS", unit: "MiB"},
	},
	defaults:      config.ChartConfig{Charts: []config.ChartSpec{{XAxis: "round", Metrics: []string{"throughput", "p99"}, Layout: config.LayoutPanels}}},
	baselineLabel: "Baseline", candidateLabel: "With factors",
}
