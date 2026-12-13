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

package memtier

import (
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func ScrapeDefaults() config.Plan {
	return config.Plan{
		Name:           "metrics.scrape",
		Revision:       2,
		Tool:           "memtier_benchmark",
		Rounds:         3,
		Order:          "swap_each_round",
		Warmup:         5 * time.Second,
		Duration:       30 * time.Second,
		ScrapeInterval: 10 * time.Second,
		Args:           []string{"--threads=2", "--clients=10", "--pipeline=1", "--ratio=1:1", "--data-size=64"},
	}
}
