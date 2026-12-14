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

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/runner"
)

func workloadLabel(dir string, status runner.Status) (string, error) {
	fallback := measurement.CaseLabel(status.CaseLabel)
	if status.Case < 1 {
		return fallback, nil
	}
	// Status needs the frozen plan, without decoding the growing command history.
	var manifest struct {
		Plan config.Plan `json:"plan"`
	}
	path := filepath.Join(dir, "manifest.json")
	if err := measurement.Load(path, &manifest); err != nil {
		if os.IsNotExist(err) {
			return fallback, nil
		}
		return "", fmt.Errorf("read workload from %s: %w", path, err)
	}
	plan := manifest.Plan
	if status.Case > len(plan.Combinations) {
		return fallback, nil
	}
	combination := plan.Combinations[status.Case-1]
	programs := []string{}
	for _, program := range combination.Programs {
		dimensions := []config.Dimension{}
		for _, dimension := range combination.Dimensions {
			if dimension.Program == program.Name {
				dimensions = append(dimensions, dimension)
			}
		}
		if program.Load != config.LoadGenerator && len(dimensions) == 0 {
			continue
		}
		programs = append(programs, programWorkload(program, dimensions, plan.Tools[program.Name].Kind))
	}
	if len(programs) == 0 {
		return fallback, nil
	}
	return strings.Join(programs, " / "), nil
}

func programWorkload(program config.Program, dimensions []config.Dimension, kind config.ToolKind) string {
	parts := []string{program.Name}
	hasIOParameters := false
	if kind == config.ToolFio {
		if workload, err := config.DescribeIO(program.Args); err == nil {
			hasIOParameters = true
			parts[0] += " " + workload.Mode
			parts = append(parts,
				fmt.Sprintf("jobs=%d", workload.Jobs),
				fmt.Sprintf("iodepth=%d", workload.Depth),
				"bs="+workload.Block,
			)
		}
	}
	for _, dimension := range dimensions {
		if hasIOParameters {
			switch dimension.Option {
			case "--rw", "--readwrite", "--numjobs", "--iodepth", "--bs", "--blocksize":
				continue
			}
		}
		parts = append(parts, strings.TrimLeft(dimension.Option, "-")+"="+dimension.Value)
	}
	if len(parts) == 1 {
		return program.Name + " (fixed parameters)"
	}
	if hasIOParameters {
		return strings.Join(parts, " | ")
	}
	return parts[0] + " " + strings.Join(parts[1:], " | ")
}
