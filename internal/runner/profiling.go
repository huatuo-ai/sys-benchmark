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
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/bamai"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/profiler"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
)

func validateProfiling(p config.Plan) error {
	definition, known := definitions[p.Business]
	if !known {
		return fmt.Errorf("unknown CPU benchmark %s", p.Name)
	}
	if p.Legacy {
		return fmt.Errorf("%s requires benchmarks/programs configuration", p.Name)
	}
	if p.Duration%time.Second != 0 || p.Warmup%time.Second != 0 {
		return fmt.Errorf("CPU profiling requires whole-second measurement windows")
	}
	if p.Duration < 3*time.Second || p.Duration > 24*time.Hour {
		return fmt.Errorf("CPU measurement duration must be 3s..24h for resource-window coverage")
	}
	if len(definition.servers) > 0 {
		if err := tool.ValidateLoad(p, p.Business, definition.servers); err != nil {
			return err
		}
	}
	for _, combination := range p.Combinations {
		servers, clients := 0, 0
		for _, program := range combination.Programs {
			switch program.Load {
			case config.LoadServer:
				servers++
			case config.LoadGenerator:
				clients++
				if p.Business == "schbench" {
					runtime, _ := config.Option(program.Args, "--runtime")
					output, _ := config.Option(program.Args, "--json")
					if program.Tool == "docker" || runtime != "{phase_seconds}" || output != "-" {
						return fmt.Errorf("schbench requires a native loadgen with --runtime={phase_seconds} and --json=-")
					}
				}
			case config.LoadFactor:
				kind := p.Tools[program.Name].Kind
				if kind != config.ToolProfiler && kind != config.ToolBamai {
					return fmt.Errorf("unsupported application factor %s", kind)
				}
				if program.Tool == "docker" {
					return fmt.Errorf("CPU factors must run on the native host")
				}
				if p.Tools[program.Name].Kind == config.ToolBamai {
					if _, ok := config.Option(program.Args, "--config"); !ok {
						return fmt.Errorf("scheduler factor %s requires explicit bamai --config", program.Name)
					}
					continue
				}
				if p.Business == "schbench" {
					return fmt.Errorf("schbench requires a scheduler observer; it has no persistent server PID for profiling")
				}
				language, ok := config.Option(program.Args, "--language")
				if !ok || language != definition.language {
					return fmt.Errorf("factor %s requires a supported --language", program.Name)
				}
				if pid, exists := config.Option(program.Args, "--pid"); !exists || pid != "{workload_pid}" {
					return fmt.Errorf("factor %s requires explicit --pid", program.Name)
				}
				format, _ := config.Option(program.Args, "--output-format")
				if format != "collapsed" {
					return fmt.Errorf("factor %s requires collapsed output for coverage validation", program.Name)
				}
				level, _ := config.Option(program.Args, "--log-level")
				if level != "info" && level != "debug" && level != "trace" {
					return fmt.Errorf("factor %s requires --log-level=info/debug/trace for readiness evidence", program.Name)
				}
				if _, ok = config.Option(program.Args, "--output-path"); !ok {
					return fmt.Errorf("factor %s requires explicit --output-path", program.Name)
				}
				if language == "python" {
					duration, _ := config.Option(program.Args, "--duration")
					interval, _ := config.Option(program.Args, "--aggr-interval")
					if duration != interval {
						return fmt.Errorf("Python profiler requires equal duration and aggr-interval")
					}
				}
			}
		}
		if p.Business == "schbench" && (servers != 0 || clients != 1) {
			return fmt.Errorf("schbench requires one loadgen and no servers")
		}
		if p.Business == "redis" && (servers != 1 || clients != 1) {
			return fmt.Errorf("current Redis CPU adapter requires one server and one memtier loadgen")
		}
	}
	return nil
}

type capture struct {
	Samples []host.Observation `json:"samples"`
	Failure string             `json:"failure,omitempty"`
}

type factor struct {
	program config.Program
	process *execution.Process
	raw     string
	ready   time.Time
}

func (s *session) measureApplication(ctx context.Context, group *groupRun, phase func(string) error) (err error) {
	sample := group.Sample

	p := s.Manifest.Plan
	raw, variables, engine := group.Raw, group.Variables, group.Executor

	programs := slices.Clone(p.Combinations[sample.Case-1].Programs)
	for i, program := range programs {
		if p.Tools[program.Name].Kind == config.ToolBamai && program.Load == config.LoadFactor {
			if programs[i], err = bamai.PrepareScheduler(program, variables); err != nil {
				return err
			}
		}
	}
	evaluation, err := openBusiness(s.Archive, sample, variables, raw, &tool.Load{Services: &execution.Services{
		Archive:     s.Archive,
		Combination: p.Combinations[sample.Case-1],
		Sample:      sample,
		Variables:   variables,
		Raw:         raw,
		Executor:    engine,
	},
	})
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err = errors.Join(err, evaluation.Close(cleanup))
	}()
	if err = phase("workload setup"); err != nil {
		return err
	}
	businessProcesses, err := evaluation.Prepare(ctx)
	if err != nil {
		return err
	}
	if err = phase("workload warmup"); err != nil {
		return err
	}
	if p.Warmup > 0 {
		if _, err = evaluation.RunPhase(ctx, "warmup", p.Warmup); err != nil {
			return err
		}
	}
	var factors []factor
	defer func() {
		for i := len(factors) - 1; i >= 0; i-- {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			var stopErr error
			if p.Tools[factors[i].program.Name].Kind == config.ToolBamai {
				stopErr = factors[i].process.Stop(cleanup, syscall.SIGTERM)
			} else {
				stopErr = profiler.Stop(cleanup, factors[i].process)
			}
			cancel()
			err = errors.Join(err, stopErr)
		}
	}()
	if sample.Group == "candidate" {
		for _, program := range programs {
			if program.Load != config.LoadFactor {
				continue
			}
			factorRaw := filepath.Join(raw, "factor", program.Name)
			if p.Tools[program.Name].Kind != config.ToolBamai {
				if err = profiler.Prepare(s.Archive, program, factorRaw); err != nil {
					return err
				}
			}
			process, startErr := engine.Start(ctx, program, variables, factorRaw)
			if startErr != nil {
				return startErr
			}
			factors = append(factors, factor{
				program: program,
				process: process,
				raw:     factorRaw,
			})
			if p.Tools[program.Name].Kind != config.ToolBamai {
				pid, _ := config.Option(process.Argv, "--pid")
				output, _ := config.Option(process.Argv, "--output-path")
				if !filepath.IsAbs(output) {
					output = filepath.Join(factorRaw, output)
				}
				relative, pathErr := filepath.Rel(factorRaw, output)
				if pid != variables["workload_pid"] || pathErr != nil || !filepath.IsLocal(relative) {
					return fmt.Errorf("factor %s requires the complete business PID set and output inside its raw directory", program.Name)
				}
			}
			if err = phase("waiting for sampler"); err != nil {
				return err
			}
			if p.Tools[program.Name].Kind == config.ToolBamai {
				err = bamai.WaitScheduler(ctx, s.Archive, process, program, variables, factorRaw, sample.Round, sample.Group)
			} else {
				err = profiler.WaitReady(ctx, process)
			}
			if err != nil {
				return err
			}
			factors[len(factors)-1].ready = time.Now()
		}
	}
	processes := map[string][]host.Process{"business": businessProcesses}
	trees := map[string]host.Process{}
	for _, f := range factors {
		if f.process.Identity.PID > 0 {
			trees["factor."+f.program.Name] = f.process.Identity
		}
	}
	loadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sampling, stopSampling := context.WithCancel(loadCtx)
	done := make(chan capture, 1)
	go func() {
		result := capture{}
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			snapshot, err := host.Observe(processes, trees)
			if err != nil {
				result.Failure = err.Error()
				cancel()
				done <- result
				return
			}
			result.Samples = append(result.Samples, snapshot)
			for _, f := range factors {
				if err = f.process.Alive(); err != nil {
					result.Failure = err.Error()
					cancel()
					done <- result
					return
				}
			}
			select {
			case <-sampling.Done():
				done <- result
				return
			case <-tick.C:
			}
		}
	}()
	if err = phase("measurement"); err != nil {
		stopSampling()
		<-done
		return err
	}
	measured, measureErr := evaluation.RunPhase(loadCtx, "measure", p.Duration)
	stopSampling()
	observed := <-done
	saveErr := measurement.Save(filepath.Join(raw, "observation.json"), observed)
	if measureErr != nil || saveErr != nil || observed.Failure != "" {
		if observed.Failure != "" {
			measureErr = errors.Join(measureErr, errors.New(observed.Failure))
		}
		return errors.Join(measureErr, saveErr)
	}
	sample.Window = measurement.Window{
		Started:  measured.Start,
		Finished: measured.Finish,
	}
	sample.Metrics = measured.Metrics
	if err = s.align(sample, observed); err != nil {
		return err
	}
	for i := range factors {
		f := &factors[i]
		if f.ready.After(measured.Start) {
			return fmt.Errorf("factor %s started after measured interval", f.program.Name)
		}
		var evidence measurement.ProfileEvidence
		var err error
		if p.Tools[f.program.Name].Kind == config.ToolBamai {
			evidence, err = bamai.VerifyScheduler(ctx, s.Archive, f.process, f.program, variables, f.raw, sample.Round, sample.Group)
		}
		if err != nil {
			return err
		}
		cleanup, release := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		var stopErr error
		if p.Tools[f.program.Name].Kind == config.ToolBamai {
			stopErr = f.process.Stop(cleanup, syscall.SIGTERM)
		} else {
			stopErr = profiler.Stop(cleanup, f.process)
		}
		release()
		if stopErr != nil {
			return stopErr
		}
		if f.process.Finished.Before(measured.Finish) {
			return fmt.Errorf("factor %s ended before measured interval", f.program.Name)
		}

		if p.Tools[f.program.Name].Kind != config.ToolBamai {
			evidence, err = profiler.Verify(f.raw, f.program.Name, businessProcesses, definitions[p.Business].symbols)
			if err != nil {
				return err
			}
		}

		evidence.Started = f.ready
		evidence.Finished = f.process.Finished
		sample.Profiles = append(sample.Profiles, evidence)
	}
	sample.Evidence = fmt.Sprintf("业务进程 %v，正式窗口 %s，验证 factor %d 个", variables["workload_pid"], measured.Finish.Sub(measured.Start), len(factors))
	return nil
}

func (s *session) align(sample *measurement.Sample, c capture) error {
	var samples []host.Observation
	for _, row := range c.Samples {
		if !row.At.Before(sample.Window.Started) && !row.At.After(sample.Window.Finished) {
			samples = append(samples, row)
		}
	}
	if len(samples) < 2 {
		return fmt.Errorf("insufficient resource sampling coverage")
	}
	first, last := samples[0], samples[len(samples)-1]
	duration := last.At.Sub(first.At).Seconds()
	if duration <= 0 || duration < sample.Window.Finished.Sub(sample.Window.Started).Seconds()/2 {
		return fmt.Errorf("invalid resource sampling interval")
	}
	sample.Diagnostics = map[string]float64{}
	for name, initial := range first.Processes {
		final := last.Processes[name]
		if len(initial) != len(final) {
			return fmt.Errorf("process set changed for %s", name)
		}
		var ticks, peak uint64
		for i, p := range initial {
			if final[i].PID != p.PID || final[i].CPU < p.CPU {
				return fmt.Errorf("process changed for %s", name)
			}
			ticks += final[i].CPU - p.CPU
		}
		for _, row := range samples {
			var rss uint64
			for _, p := range row.Processes[name] {
				rss += p.RSS
			}
			peak = max(peak, rss)
		}
		sample.Diagnostics[name+" CPU cores"] = float64(ticks) / s.ticks / duration
		sample.Diagnostics[name+" peak RSS MiB"] = float64(peak) / (1024 * 1024)
	}
	return nil
}
