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
	"fmt"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/bamai"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/curl"
)

type reading struct {
	At    time.Time `json:"time"`
	Ticks uint64    `json:"cpu_ticks"`
	RSS   uint64    `json:"rss_bytes"`
}
type request struct {
	At      time.Time     `json:"time"`
	Elapsed time.Duration `json:"elapsed_ns"`
	Error   string        `json:"error,omitempty"`
}
type captureResult struct {
	Readings []reading `json:"proc_samples"`
	Requests []request `json:"scrapes"`
	Failure  string    `json:"error,omitempty"`
}

func (s *session) observe(ctx context.Context, finished <-chan struct{}, b *bamai.Service, group string) (c captureResult) {
	interval := s.Manifest.Plan.ScrapeInterval
	requests := make(chan []request, 1)
	if group == "candidate" {
		go func() {

			var observations []request
			next := time.Now().Add(interval / 2)
			timer := time.NewTimer(time.Until(next))
			defer timer.Stop()
			for {
				select {
				case <-finished:
					requests <- observations
					return
				case <-ctx.Done():
					requests <- observations
					return
				case <-timer.C:
					start := time.Now()
					requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
					err := curl.Scrape(requestCtx, s.factorArgs)
					cancel()

					r := request{
						At:      start,
						Elapsed: time.Since(start),
					}
					if err != nil {
						r.Error = err.Error()
					}
					observations = append(observations, r)
					// Skip missed deadlines; a slow response must not cause a burst.
					next = next.Add(interval)
					if delay := time.Since(next); delay >= 0 {
						next = next.Add((delay/interval + 1) * interval)
					}
					timer.Reset(time.Until(next))
				}
			}
		}()
		defer func() { c.Requests = <-requests }()
	}

	poll := time.NewTicker(min(250*time.Millisecond, interval))
	defer poll.Stop()
	for {
		process, err := host.ReadProcess(b.Process.Identity.PID)
		if err != nil {
			c.Failure = err.Error()
			return c
		}
		c.Readings = append(c.Readings, reading{
			At:    time.Now(),
			Ticks: process.CPU,
			RSS:   process.RSS,
		})
		select {
		case <-finished:
			return c
		case <-ctx.Done():
			return c
		case <-poll.C:
		}
	}
}

// Use memtier's measured interval. Client preparation and final JSON serialization
// can take measurable time on constrained hosts.
func (c captureResult) align(m measurement.Reading, hz float64, interval time.Duration, group string) (string, error) {
	var first, last reading
	var rss uint64
	for _, r := range c.Readings {
		if r.At.Before(m.Start) || r.At.After(m.Finish) {
			continue
		}
		if first.At.IsZero() {
			first = r
		}
		last = r
		rss = max(rss, r.RSS)
	}
	elapsed := last.At.Sub(first.At)
	if elapsed <= 0 || elapsed < (m.Finish.Sub(m.Start))/2 || last.Ticks < first.Ticks {
		return "", fmt.Errorf("insufficient proc sample coverage within the memtier window (%s)", elapsed)
	}
	m.Metrics["bamai CPU cores"] = float64(last.Ticks-first.Ticks) / hz / elapsed.Seconds()
	m.Metrics["bamai peak RSS MiB"] = float64(rss) / (1024 * 1024)

	var count int
	var total time.Duration
	for _, r := range c.Requests {
		if r.At.Before(m.Start) || r.At.After(m.Finish) {
			continue
		}
		count++
		if r.Error != "" {
			return "", fmt.Errorf("scrape during measured workload: %s", r.Error)
		}
		total += r.Elapsed
	}
	// A duration that isn't an exact multiple of the interval may contain
	// either neighboring integer number of deadlines.
	minimum := int(m.Finish.Sub(m.Start).Round(time.Millisecond) / interval)
	if group == "candidate" && count < max(1, minimum) {
		return "", fmt.Errorf("only %d scrapes in the measured workload (minimum %d)", count, max(1, minimum))
	}
	return fmt.Sprintf("实际抓取 %d 次，成功 %d 次，总耗时 %s，进程采样覆盖 %s", count, count, total, elapsed), nil
}
