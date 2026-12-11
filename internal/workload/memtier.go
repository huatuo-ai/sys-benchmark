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

package workload

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func ValidateMemtier(p config.Plan) error {
	host, port, err := net.SplitHostPort(p.Environment.RedisAddress)
	n, portErr := strconv.Atoi(port)
	if err != nil || host == "" || portErr != nil || n < 1 || n > 65535 {
		return fmt.Errorf("metrics.scrape requires environment.redis_address in host:port form")
	}
	if p.Duration%time.Second != 0 || p.Warmup%time.Second != 0 || p.ScrapeInterval <= 0 || p.ScrapeInterval > p.Duration {
		return fmt.Errorf("memtier requires whole seconds and a positive scrape_interval within duration")
	}
	for _, arg := range p.Args {
		name, _, _ := strings.Cut(arg, "=")
		if !strings.HasPrefix(name, "--") {
			return fmt.Errorf("use memtier long options, got %q", arg)
		}
		switch name {
		case "--server", "--host", "--port", "--uri", "--unix-socket", "--protocol", "--cluster-mode", "--command", "--authenticate", "--key-prefix", "--key-minimum", "--key-maximum", "--expiry-range", "--test-time", "--requests", "--run-count", "--json-out-file", "--print-percentiles":
			return fmt.Errorf("memtier option %q conflicts with the managed Redis workload", arg)
		}
	}
	return nil
}

type RedisMeasurement struct {
	Start   time.Time
	Finish  time.Time
	Metrics map[string]float64
}

func ParseMemtier(path string, duration time.Duration) (measured RedisMeasurement, err error) {
	var doc struct {
		All struct {
			Runtime struct {
				Start  int64  `json:"Start time"`
				Finish int64  `json:"Finish time"`
				Unit   string `json:"Time unit"`
			} `json:"Runtime"`
			Totals struct {
				Errors      int64    `json:"Connection Errors"`
				Ops         *float64 `json:"Ops/sec"`
				P99         *float64 `json:"p99.00Latency"`
				Percentiles struct {
					P99 *float64 `json:"p99.00"`
				} `json:"Percentile Latencies"`
			} `json:"Totals"`
		} `json:"ALL STATS"`
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return measured, err
	}
	if err = json.Unmarshal(b, &doc); err != nil {
		return measured, fmt.Errorf("decode memtier: %w", err)
	}
	window := doc.All.Runtime
	measured.Start = time.UnixMilli(window.Start)
	measured.Finish = time.UnixMilli(window.Finish)
	if window.Unit != "MILLISECONDS" || window.Start <= 0 || measured.Finish.Sub(measured.Start) < duration-time.Millisecond {
		return measured, fmt.Errorf("insufficient memtier measurement window: %+v", window)
	}
	t := doc.All.Totals
	if t.Errors != 0 {
		return measured, fmt.Errorf("memtier recorded %d connection errors", t.Errors)
	}
	if t.Ops == nil || *t.Ops <= 0 {
		return measured, fmt.Errorf("missing positive memtier Totals Ops/sec")
	}
	if t.P99 == nil {
		t.P99 = t.Percentiles.P99
	}
	if t.P99 == nil || *t.P99 < 0 {
		return measured, fmt.Errorf("missing memtier total P99 latency")
	}
	measured.Metrics = map[string]float64{
		"Redis ops/s":  *t.Ops,
		"Redis P99 ms": *t.P99,
	}
	return measured, nil
}
