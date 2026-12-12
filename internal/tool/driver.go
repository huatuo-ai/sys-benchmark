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

package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

// Dataset binds preparation to the exact native loadgen options.
func Dataset(args []string) (int, int, error) {
	keys, size := 10000, 256
	for option, destination := range map[string]*int{"--keys": &keys, "--payload-size": &size} {
		if value, ok := config.Option(args, option); ok {
			n, err := strconv.Atoi(value)
			if err != nil {
				return 0, 0, fmt.Errorf("invalid %s: %w", option, err)
			}
			*destination = n
		}
	}
	if keys < 1000 || keys > 1000000 || size < 16 || size > 65536 || int64(keys)*int64(size) > 1<<30 {
		return 0, 0, fmt.Errorf("dataset requires 1000..1000000 keys, 16..65536 bytes, at most 1 GiB")
	}
	return keys, size, nil
}

// Histogram uses microsecond buckets up to 1 ms, then 1% logarithmic buckets.
// P99 is reported as the bucket upper bound; memory is independent of throughput.
type Histogram struct {
	buckets [3000]uint64
	count   uint64
}

func (h *Histogram) Add(d time.Duration) {
	us := max(float64(d)/float64(time.Microsecond), 1)
	i := int(math.Ceil(us)) - 1
	if us > 1000 {
		i = 1000 + int(math.Ceil(math.Log(us/1000)/math.Log(1.01)))
	}
	i = min(i, len(h.buckets)-1)
	h.buckets[i]++
	h.count++
}

func (h *Histogram) Merge(other *Histogram) {
	for i, n := range other.buckets {
		h.buckets[i] += n
	}
	h.count += other.count
}

func (h *Histogram) P99() float64 {
	threshold := h.count - h.count/100
	var sum uint64
	for i, n := range h.buckets {
		sum += n
		if sum >= threshold {
			if i < 1000 {
				return float64(i+1) / 1000
			}
			return math.Pow(1.01, float64(i-1000))
		}
	}
	return 0
}

// Concurrent times successful, verified operations including the final in-flight
// request. Any request error invalidates the entire phase rather than increasing QPS.
func Concurrent(ctx context.Context, duration time.Duration, workers int, operation func(context.Context, int, uint64) error) (measurement.Reading, error) {
	var measured measurement.Reading
	if duration <= 0 || duration > 24*time.Hour || workers < 1 || workers > 1024 {
		return measured, fmt.Errorf("duration must be in (0,24h] and concurrency in [1,1024]")
	}
	active, cancel := context.WithCancel(ctx)
	defer cancel()
	begin := make(chan struct{})
	results := make([]Histogram, workers)
	failures := make([]error, workers)
	var wg sync.WaitGroup
	deadline := time.Time{}
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-begin
			for sequence := uint64(i); time.Now().Before(deadline); sequence += uint64(workers) {
				started := time.Now()
				if err := operation(active, i, sequence); err != nil {
					failures[i] = err
					cancel()
					return
				}
				results[i].Add(time.Since(started))
			}
		}()
	}
	measured.Start = time.Now()
	deadline = measured.Start.Add(duration)
	close(begin)
	wg.Wait()
	measured.Finish = time.Now()
	if err := ctx.Err(); err != nil {
		return measured, err
	}
	var totals Histogram
	for i := range workers {
		if failures[i] != nil {
			return measured, fmt.Errorf("loadgen worker %d: %w", i, failures[i])
		}
		totals.Merge(&results[i])
	}
	if totals.count == 0 {
		return measured, fmt.Errorf("no verified operations completed")
	}
	measured.Metrics = map[string]float64{
		"throughput ops/s": float64(totals.count) / measured.Finish.Sub(measured.Start).Seconds(),
		"P99 ms":           totals.P99(),
	}
	measured.Completed = totals.count
	measured.LatencyBuckets = append([]uint64(nil), totals.buckets[:]...)
	measured.LatencySchema = "microseconds-1..1000, then 1000*1.01^(index-1000) microseconds; upper bounds"
	return measured, nil
}

// HTTP owns a local benchmark connection pool. It never follows redirects,
// preventing a configured local endpoint from silently becoming a remote load.
type HTTP struct {
	Client *http.Client
}

func NewHTTP() *HTTP {
	return &HTTP{
		Client: &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 1024,
				MaxConnsPerHost:     1024,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (h *HTTP) JSON(ctx context.Context, method, url, body string, response any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (16<<20)+1))
	if err != nil {
		return err
	}
	if len(data) > 16<<20 {
		return fmt.Errorf("HTTP response exceeds 16 MiB")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: HTTP %d: %.1024s", method, url, resp.StatusCode, data)
	}
	if response != nil {
		if err = json.Unmarshal(data, response); err != nil {
			return fmt.Errorf("decode %s: %w", url, err)
		}
	}
	return nil
}

func (h *HTTP) Ready(ctx context.Context, url string) error {
	bounded, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		if last = h.JSON(bounded, http.MethodGet, url, "", nil); last == nil {
			return nil
		}
		select {
		case <-bounded.Done():
			return fmt.Errorf("endpoint readiness: %w: %v", bounded.Err(), last)
		case <-ticker.C:
		}
	}
}
