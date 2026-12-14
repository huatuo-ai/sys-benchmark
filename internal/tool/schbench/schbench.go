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

package schbench

import (
	"bufio"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

const (
	Throughput = "schbench requests/s"
	WakeupP99  = "schbench wakeup P99 us"
	RequestP99 = "schbench request P99 ms"
)

type Evaluation struct{ *execution.Services }

func (e *Evaluation) Prepare(context.Context) ([]host.Process, error) {
	for _, program := range e.Combination.Programs {
		if program.Load == config.LoadGenerator {
			e.Client = program
			return nil, nil
		}
	}
	return nil, fmt.Errorf("schbench loadgen missing from combination")
}

func (e *Evaluation) RunPhase(ctx context.Context, phase string, duration time.Duration) (measurement.Reading, error) {
	var measured measurement.Reading
	seconds := int64(duration / time.Second)
	e.Variables["phase_seconds"] = strconv.FormatInt(seconds, 10)
	bounded, cancel := context.WithTimeout(ctx, duration+30*time.Second)
	defer cancel()
	process, err := e.Executor.Start(bounded, e.Client, e.Variables, filepath.Join(e.Raw, phase))
	if err != nil {
		return measured, err
	}
	if err := process.Wait(bounded); err != nil {
		return measured, fmt.Errorf("run schbench: %w (see %s)", err, process.Stderr)
	}
	var result struct {
		Int struct {
			Runtime    int64   `json:"runtime"`
			WakeupP99  *uint64 `json:"wakeup_latency_pct99.0"`
			RequestP99 *uint64 `json:"request_latency_pct99.0"`
		} `json:"int"`
	}
	if err := measurement.Load(process.Stdout, &result); err != nil {
		return measured, err
	}
	if result.Int.Runtime != seconds || result.Int.WakeupP99 == nil || result.Int.RequestP99 == nil {
		return measured, fmt.Errorf("expected %ds schbench latency summary with both P99 values in %s", seconds, process.Stdout)
	}
	rate, err := averageRPS(process.Stderr)
	if err != nil {
		return measured, err
	}
	if phase == "measure" {
		e.Variables["workload_pid"] = strconv.Itoa(process.Identity.PID)
	}
	measured.Start, measured.Finish = process.Started, process.Finished
	measured.Metrics = map[string]float64{
		Throughput: rate,
		WakeupP99:  float64(*result.Int.WakeupP99),
		RequestP99: float64(*result.Int.RequestP99) / 1000,
	}
	return measured, nil
}

// schbench writes interval percentiles to JSON and the whole-run mean to stderr.
func averageRPS(path string) (float64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if value, ok := strings.CutPrefix(scanner.Text(), "average rps:"); ok {
			rate, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
				return 0, fmt.Errorf("invalid schbench average rps %q in %s", value, path)
			}
			return rate, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("missing schbench average rps in %s", path)
}
