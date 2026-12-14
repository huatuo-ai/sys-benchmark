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

package config

import (
	"fmt"
	"math"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// StorageMode selects the filesystem containing the iotracing workload files.
type StorageMode string

const (
	StorageHostFile StorageMode = "host_file"
	StorageLoop     StorageMode = "loop"
)

// Plan is the resolved configuration archived before the worker starts measurement.
type Plan struct {
	Retest   *RetestPolicy           `json:"retest,omitempty"`
	Services map[string]string       `json:"services,omitempty"`
	Method   Method                  `json:"method,omitempty"`
	Business string                  `json:"business,omitempty"`
	Tools    map[string]ToolIdentity `json:"tools,omitempty"`

	Programs       []Program     `json:"programs,omitempty"`
	Combinations   []Combination `json:"combinations,omitempty"`
	ImagesFile     string        `json:"images_file,omitempty"`
	Images         []string      `json:"images,omitempty"`
	Legacy         bool          `json:"legacy_config,omitempty"`
	StorageMode    StorageMode   `json:"storage_mode,omitempty"`
	Matrix         Matrix        `json:"matrix,omitempty"`
	Cases          []IOCase      `json:"cases,omitempty"`
	ScrapeInterval time.Duration `json:"scrape_interval_ns,omitempty"`
	Name           string        `json:"name"`
	Revision       int           `json:"revision"`
	Environment    Environment   `json:"environment"`
	Tool           string        `json:"tool"`
	Args           []string      `json:"args"`
	Rounds         int           `json:"rounds"`
	Order          string        `json:"order"`
	Warmup         time.Duration `json:"warmup_ns"`
	Duration       time.Duration `json:"duration_ns"`
}

// MarshalConfig encodes the resolved settings for the run's bench.yaml.
// The manifest records the individual cases of a built-in fio sweep.
func (p *Plan) MarshalConfig() ([]byte, error) {
	var retest *RetestOptions
	if p.Retest != nil {
		retest = &RetestOptions{
			MaxRounds:   &p.Retest.MaxRounds,
			MeanPercent: &p.Retest.MeanPercent,
			PairPercent: &p.Retest.PairPercent,
		}
	}
	scenario := Benchmark{
		Name:   p.Name,
		Retest: retest,
		Settings: Settings{
			Rounds:   &p.Rounds,
			Order:    &p.Order,
			Warmup:   &p.Warmup,
			Duration: &p.Duration,
		},
	}
	if !p.Legacy && len(p.Programs) > 0 {
		imagesFile := p.ImagesFile
		if len(p.Images) > 0 {
			imagesFile = "images.lock"
		}
		scenario.Programs = p.Programs
		return yaml.Marshal(Config{
			Environment: p.Environment,
			ImagesFile:  imagesFile,
			Benchmarks:  []Benchmark{scenario},
		})
	}
	scenario.Tool = &p.Tool
	scenario.Matrix = p.Matrix
	if p.Matrix != nil || len(p.Cases) <= 1 {
		scenario.Args = &p.Args
	}
	if p.ScrapeInterval != 0 {
		scenario.ScrapeInterval = &p.ScrapeInterval
	}
	if p.StorageMode != "" {
		scenario.StorageMode = &p.StorageMode
	}

	return yaml.Marshal(Config{
		Environment: p.Environment,
		Scenarios:   []Benchmark{scenario},
	})
}

func (c Config) Resolve(plan Plan) (Plan, error) {
	if c.Environment.WorkDir == "" || c.Environment.EvaluatedToolDir == "" {
		return plan, fmt.Errorf("run requires environment.work_dir and environment.evaluated_tool_dir")
	}
	plan.Environment = c.Environment
	plan.ImagesFile = c.ImagesFile
	plan.Legacy = c.Benchmarks == nil
	entries := c.Scenarios
	if !plan.Legacy {
		entries = c.Benchmarks
	}
	policy := DefaultRetestPolicy()
	plan.Retest = &policy
	settings := []Settings{c.Defaults}
	seen := map[string]bool{}
	for _, s := range entries {
		if s.Name == "" || seen[s.Name] {
			return plan, fmt.Errorf("empty or duplicate scenario name %q", s.Name)
		}
		seen[s.Name] = true
		if s.Name != plan.Name {
			continue
		}
		if s.Retest != nil {
			if err := s.Retest.apply(&policy); err != nil {
				return plan, err
			}
		}
		if s.StorageMode != nil {
			if plan.Name != "iotracing" {
				return plan, fmt.Errorf("%s does not support storage_mode", s.Name)
			}
			switch *s.StorageMode {
			case StorageHostFile, StorageLoop:
				plan.StorageMode = *s.StorageMode
			default:
				return plan, fmt.Errorf("invalid storage_mode %q: expected host_file or loop", *s.StorageMode)
			}
		}
		if s.ScrapeInterval != nil {
			if plan.ScrapeInterval == 0 {
				return plan, fmt.Errorf("%s has no scrape_interval", s.Name)
			}
			plan.ScrapeInterval = *s.ScrapeInterval
		}
		if s.Tool != nil && *s.Tool != plan.Tool {
			return plan, fmt.Errorf("%s requires tool %s", s.Name, plan.Tool)
		}
		if s.Args != nil {
			plan.Args = *s.Args
		}
		if s.Matrix != nil || s.Args != nil && plan.Tool == "fio" {
			if plan.Tool != "fio" {
				return plan, fmt.Errorf("%s does not support an I/O matrix", plan.Name)
			}
			var err error
			plan.Matrix = s.Matrix
			plan.Cases, err = s.Matrix.Expand(plan.Args)
			if err != nil {
				return plan, err
			}
		}
		if s.Programs != nil {
			plan.Programs = s.Programs
		}
		settings = append(settings, s.Settings)
	}
	for _, s := range settings {
		if s.Rounds != nil {
			plan.Rounds = *s.Rounds
		}
		if s.Order != nil {
			plan.Order = *s.Order
		}
		if s.Warmup != nil {
			plan.Warmup = *s.Warmup
		}
		if s.Duration != nil {
			plan.Duration = *s.Duration
		}
	}
	if plan.Rounds < 1 || plan.Order != "swap_each_round" {
		return plan, fmt.Errorf("expected positive rounds and order swap_each_round")
	}
	if plan.Duration <= 0 || plan.Warmup < 0 || plan.Duration > math.MaxInt64-2*time.Minute || plan.Warmup > math.MaxInt64-2*time.Minute-plan.Duration {
		return plan, fmt.Errorf("invalid measurement window: warmup=%s duration=%s", plan.Warmup, plan.Duration)
	}
	if !plan.Legacy {
		if !seen[plan.Name] {
			return plan, fmt.Errorf("benchmark %q is not configured", plan.Name)
		}
		for _, e := range entries {
			if e.Name == plan.Name && (e.Tool != nil || e.Args != nil || e.Matrix != nil || e.StorageMode != nil) {
				return plan, fmt.Errorf("benchmark %s: use programs; legacy tool, args, matrix and storage_mode are not supported here", plan.Name)
			}
		}
		plan.Cases = nil
	}
	plan.Environment.ResultsDir = filepath.Join(plan.Environment.WorkDir, "runs")
	if err := plan.resolvePrograms(); err != nil {
		return plan, err
	}
	return plan, nil
}
