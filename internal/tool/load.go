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

// Package tool defines supported tool identities and the built-in loadgen protocol.
package tool

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

type Load struct{ *execution.Services }

func (e *Load) RunPhase(ctx context.Context, phase string, duration time.Duration) (measurement.Reading, error) {
	var measured measurement.Reading
	raw := filepath.Join(e.Raw, phase)
	values := make(map[string]string, len(e.Variables)+2)
	for key, value := range e.Variables {
		values[key] = value
	}
	values["phase_seconds"] = strconv.FormatInt(int64(duration/time.Second), 10)
	values["raw_dir"] = raw
	var args []string
	for _, arg := range e.Client.Args {
		value, err := config.Render(arg, values)
		if err != nil {
			return measured, err
		}
		args = append(args, value)
	}
	output, ok := config.Option(args, "--output")
	if !ok || filepath.Dir(output) != raw {
		return measured, fmt.Errorf("loadgen requires --output={raw_dir}/measurement.json")
	}
	seconds, ok := config.Option(args, "--duration")
	if !ok || seconds != values["phase_seconds"] {
		return measured, fmt.Errorf("loadgen --duration must equal phase_seconds")
	}
	bounded, cancel := context.WithTimeout(ctx, duration+2*time.Minute)
	defer cancel()
	process, err := e.Executor.Start(bounded, e.Client, values, raw)
	if err != nil {
		return measured, err
	}
	if err = process.Wait(bounded); err != nil {
		return measured, err
	}
	if err = measurement.Load(output, &measured); err != nil {
		return measured, err
	}
	if measured.Start.Before(process.Started) || measured.Finish.After(process.Finished) || measured.Finish.Sub(measured.Start) < duration*9/10 {
		return measured, fmt.Errorf("loadgen returned an invalid measurement window")
	}
	if len(measured.Metrics) == 0 {
		return measured, fmt.Errorf("loadgen returned no business metrics")
	}
	for key, value := range measured.Metrics {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return measured, fmt.Errorf("invalid business metric %s", key)
		}
	}
	return measured, nil
}

// Validate binds explicit server names and the product loadgen command at config
// time. Server names are endpoint references; load still determines participation.
func ValidateLoad(p config.Plan, kind string, servers []string) error {
	for _, combination := range p.Combinations {
		found := map[string]bool{}
		clients := 0
		for _, program := range combination.Programs {
			if program.Load == config.LoadServer {
				if program.Tool != "docker" {
					return fmt.Errorf("%s server %s must use Docker", kind, program.Name)
				}
				found[program.Name] = true
			}
			if program.Load == config.LoadGenerator {
				clients++
				if p.Tools[program.Name].Kind != config.ToolBenchmark || p.Tools[program.Name].Operation != kind {
					return fmt.Errorf("%s loadgen requires tool {benchmark_bin}, args [load, %s, ...]", kind, kind)
				}
			}
		}
		if clients != 1 || len(found) != len(servers) {
			return fmt.Errorf("%s requires one loadgen and servers %v", kind, servers)
		}
		for _, name := range servers {
			if !found[p.Services[name]] {
				return fmt.Errorf("%s requires server %s", kind, name)
			}
		}
	}
	return nil
}
