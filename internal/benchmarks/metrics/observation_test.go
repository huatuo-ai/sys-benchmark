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

package metrics

import (
	"testing"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/workload"
)

func TestAlign(t *testing.T) {
	start := time.Unix(100, 0)
	finish := start.Add(4 * time.Second)
	m := workload.RedisMeasurement{
		Start:   start,
		Finish:  finish,
		Metrics: map[string]float64{},
	}
	c := captureResult{
		Readings: []reading{
			{
				At:  start.Add(-time.Second),
				RSS: 99 << 20,
			},
			{
				At:    start,
				Ticks: 100,
				RSS:   2 << 20,
			},
			{
				At:    finish,
				Ticks: 300,
				RSS:   3 << 20,
			},
		},
		Requests: []request{
			{
				At:    start.Add(-time.Second),
				Error: "before workload",
			},
			{
				At:      start.Add(time.Second),
				Elapsed: time.Millisecond,
			},
			{
				At:      start.Add(3 * time.Second),
				Elapsed: time.Millisecond,
			},
		},
	}
	if _, err := c.align(m, 100, 2*time.Second, "candidate"); err != nil {
		t.Fatal(err)
	}
	if m.Metrics["bamai CPU cores"] != 0.5 || m.Metrics["bamai peak RSS MiB"] != 3 {
		t.Fatal(m.Metrics)
	}
	c.Requests = c.Requests[:1]
	if _, err := c.align(m, 100, time.Second, "candidate"); err == nil {
		t.Fatal("accepted missing scrapes")
	}
}
