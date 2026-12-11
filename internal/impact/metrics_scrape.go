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

import "github.com/huatuo-ai/sys-benchmark/internal/config"

var scrapeChartRules = chartRules{
	figureTitle: "Effect of Metrics Scraping on Redis and bamai Performance",
	metrics: []metric{
		{
			selector:    "ops",
			archiveName: "Redis ops/s",
			label:       "Redis operation rate",
			unit:        "ops/s",
		},
		{
			selector:    "p99",
			archiveName: "Redis P99 ms",
			label:       "Redis P99 latency",
			unit:        "ms",
		},
		{
			selector:    "cpu",
			archiveName: "bamai CPU cores",
			label:       "bamai CPU usage",
			unit:        "cores",
		},
		{
			selector:    "rss",
			archiveName: "bamai peak RSS MiB",
			label:       "bamai peak RSS",
			unit:        "MiB",
		},
	},
	defaults:       config.ChartConfig{Charts: []config.ChartSpec{{XAxis: "round", Metrics: []string{"ops", "p99", "cpu", "rss"}, Layout: config.LayoutPanels}}},
	baselineLabel:  "No active scraping",
	candidateLabel: "Periodic scraping",
}
