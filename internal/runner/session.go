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
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/bamai"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/fio"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/profiler"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/redis"
)

// session owns preflight, per-group resources, and tool-specific measurement state.
type session struct {
	*measurement.Archive
	workspace  *fio.Workspace
	ticks      float64
	url        string
	containers []string
	factorArgs []string
}

type groupRun struct {
	Sample    *measurement.Sample
	Raw       string
	Variables map[string]string
	Executor  *execution.Executor
}

func (s *session) Prepare(ctx context.Context) error {
	if err := checkConflict(); err != nil {
		return err
	}
	p := &s.Manifest.Plan
	for _, combination := range p.Combinations {
		for _, program := range combination.Programs {
			if _, err := host.CPUSet(program.CPUs); err != nil {
				return fmt.Errorf("program %s: %w", program.Name, err)
			}
		}
	}
	executor := &execution.Executor{Archive: s.Archive}
	if err := executor.Preflight(ctx, p.Programs); err != nil {
		return err
	}
	for _, combination := range p.Combinations {
		for _, program := range combination.Programs {
			if program.Tool != "docker" {
				continue
			}
			image := executor.ImageConfigs[program.Image]
			identity := p.Tools[program.Name]
			if err := tool.VerifyImage(program, identity, image.Config.Entrypoint, image.Config.Cmd); err != nil {
				return err
			}
			identity.ImageID = image.ID
			identity.Entrypoint = append([]string(nil), image.Config.Entrypoint...)
			identity.Command = append([]string(nil), image.Config.Cmd...)
			p.Tools[program.Name] = identity
		}
	}

	for _, program := range p.Programs {
		if program.Tool == "docker" {
			continue
		}
		command, err := config.Render(program.Tool, map[string]string{"evaluated_tool_dir": p.Environment.EvaluatedToolDir, "benchmark_bin": os.Args[0]})
		if err != nil {
			return err
		}
		binary, err := exec.LookPath(command)
		if err != nil {
			return err
		}
		fingerprint, err := host.Fingerprint(binary)
		if err != nil {
			return err
		}
		s.Manifest.Software[program.Name+" SHA-256"] = fingerprint
		identity := p.Tools[program.Name]
		switch identity.Kind {
		case config.ToolFio, config.ToolMemtier, config.ToolIOTracing, config.ToolProfiler, config.ToolBamai, config.ToolRedis, config.ToolCurl:
			identity.Version = host.CommandOutput(ctx, binary, "--version")
			s.Manifest.Software[program.Name+" version"] = identity.Version
		}
		if strings.HasPrefix(identity.Source, "name:") && (strings.HasPrefix(identity.Version, "未获取") || !strings.Contains(strings.ToLower(identity.Version), string(identity.Kind))) {
			return fmt.Errorf("program %s: executable version does not confirm name hint %s", program.Name, identity.Kind)
		}

		p.Tools[program.Name] = identity
	}
	variables := map[string]string{"evaluated_tool_dir": p.Environment.EvaluatedToolDir, "run_dir": s.Dir, "runtime_dir": filepath.Join(s.Dir, "runtime", "preflight")}
	for _, combination := range p.Combinations {
		for _, program := range combination.Programs {
			if program.Load != config.LoadFactor {
				continue
			}
			var fingerprints map[string]string
			var err error
			switch p.Tools[program.Name].Kind {
			case config.ToolProfiler:
				fingerprints, err = profiler.Preflight(program, variables)
			case config.ToolBamai:
				if _, err = exec.LookPath("bpftool"); err != nil {
					return err
				}
				fingerprints, err = bamai.PreflightScheduler(program, variables)
			case config.ToolIOTracing:
				path, ok := config.Option(program.Args, "--bpf-path")
				if !ok {
					return fmt.Errorf("iotracing requires --bpf-path")
				}
				path, err = config.Render(path, variables)
				if err != nil {
					return err
				}
				fingerprint, readErr := host.Fingerprint(path)
				err = readErr
				fingerprints = map[string]string{path + " SHA-256": fingerprint}
			}
			if err != nil {
				return fmt.Errorf("preflight %s: %w", program.Name, err)
			}
			for key, value := range fingerprints {
				s.Manifest.Software[key] = value
			}
		}
	}

	if p.Method != config.MethodFio {
		ticks, err := strconv.ParseFloat(host.CommandOutput(ctx, "getconf", "CLK_TCK"), 64)
		if err != nil || ticks <= 0 {
			return fmt.Errorf("invalid host CLK_TCK")
		}
		s.ticks = ticks
	}
	switch p.Method {
	case config.MethodFio:
		s.workspace = &fio.Workspace{Archive: s.Archive}
		return s.workspace.Prepare(ctx)
	case config.MethodApplication:
		return nil
	case config.MethodScrape:
		return s.prepareScrape(ctx)
	default:
		return fmt.Errorf("unsupported measurement method %q", p.Method)
	}
}

func (s *session) Measure(ctx context.Context, sample *measurement.Sample, phase func(string) error) error {
	if err := checkConflict(); err != nil {
		return err
	}
	p := s.Manifest.Plan
	raw := filepath.Join(s.Dir, sample.Raw)
	runtimeDir := filepath.Join(s.Dir, "runtime", s.Attempt, fmt.Sprintf("c%d-r%d-%s", sample.Case, sample.Round, sample.Group))
	if err := os.MkdirAll(raw, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	seconds := func(d time.Duration) string { return strconv.FormatInt(int64(d/time.Second), 10) }
	variables := map[string]string{
		"run_id":             s.Manifest.ID,
		"round":              strconv.Itoa(sample.Round),
		"evaluated_tool_dir": p.Environment.EvaluatedToolDir,
		"runtime_dir":        runtimeDir,
		"raw_dir":            raw,
		"run_dir":            s.Dir,
		"benchmark_bin":      executable,
		"redis_prefix":       fmt.Sprintf("%s-c%d-r%d-%s-", s.Manifest.ID, sample.Case, sample.Round, sample.Group),
		"warmup_seconds":     seconds(p.Warmup),
		"duration_seconds":   seconds(p.Duration),
		"phase_seconds":      seconds(p.Duration),
		"capture_seconds":    seconds(p.Warmup + p.Duration + 120*time.Second),
	}
	group := &groupRun{
		Sample:    sample,
		Raw:       raw,
		Variables: variables,
		Executor: &execution.Executor{
			Archive: s.Archive,
			Round:   sample.Round,
			Group:   sample.Group,
			Raw:     raw,
		},
	}
	switch p.Method {
	case config.MethodFio:
		return s.measureIO(ctx, group, phase)
	case config.MethodApplication:
		return s.measureApplication(ctx, group, phase)
	case config.MethodScrape:
		return s.measureScrape(ctx, group, phase)
	default:
		return fmt.Errorf("unsupported measurement method %q", p.Method)
	}
}

// cleanupData releases only persisted tool-specific ownership; it never validates
// a live workload or probes tool identity when recovering an interrupted archive.
func cleanupData(ctx context.Context, m *measurement.Manifest) error {
	switch m.Plan.Method {
	case config.MethodFio:
		return fio.Cleanup(ctx, m)
	case config.MethodScrape:
		return redis.Cleanup(ctx, m)
	case config.MethodApplication:
		return nil
	default:
		return fmt.Errorf("unknown archived measurement method %q", m.Plan.Method)
	}
}
