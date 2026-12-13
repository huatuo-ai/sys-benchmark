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

package cpu

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/command"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/container"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/huatuo"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"
)

func Validate(p config.Plan) error {
	definition, known := definitions[p.Name]
	if !known {
		return fmt.Errorf("unknown CPU benchmark %s", p.Name)
	}
	if p.Legacy {
		return fmt.Errorf("cpu.profiler requires benchmarks/programs configuration")
	}
	if p.Duration%time.Second != 0 || p.Warmup%time.Second != 0 {
		return fmt.Errorf("CPU profiling requires whole-second measurement windows")
	}
	if p.Duration < 3*time.Second || p.Duration > 24*time.Hour {
		return fmt.Errorf("CPU measurement duration must be 3s..24h for resource-window coverage")
	}
	if definition.kind != "" {
		if err := execution.Validate(p, definition.kind, definition.servers); err != nil {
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
			case config.LoadFactor:
				if program.Tool == "docker" {
					return fmt.Errorf("CPU factors must run on the native host")
				}
				if p.Name == "cpu.scheduler" {
					if _, ok := config.Option(program.Args, "--config"); !ok {
						return fmt.Errorf("scheduler factor %s requires explicit bamai --config", program.Name)
					}
					continue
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
		if definition.kind == "" && (servers != 1 || clients != 1) {
			return fmt.Errorf("current Redis CPU adapter requires one server and one memtier loadgen")
		}
	}
	return nil
}

type Session struct {
	*result.Recorder
	ticks float64
}

func (s *Session) Prepare(ctx context.Context) error {
	if err := huatuo.CheckConflict(); err != nil {
		return err
	}
	var err error
	s.ticks, err = strconv.ParseFloat(host.CommandOutput(ctx, "getconf", "CLK_TCK"), 64)
	if err != nil || s.ticks <= 0 {
		return fmt.Errorf("invalid host CLK_TCK")
	}
	engine := &container.Engine{Archive: s.Recorder}
	if err = engine.Preflight(ctx, s.Manifest.Plan.Programs); err != nil {
		return err
	}
	for _, program := range s.Manifest.Plan.Programs {
		if program.Tool == "docker" {
			continue
		}
		tool, err := config.Render(program.Tool, map[string]string{"huatuo_dir": s.Manifest.Plan.Environment.HuatuoDir, "benchmark_bin": os.Args[0]})
		if err != nil {
			return err
		}
		binary, err := exec.LookPath(tool)
		if err != nil {
			return err
		}
		fingerprint, err := host.Fingerprint(binary)
		if err != nil {
			return err
		}
		s.Manifest.Software[program.Name+" SHA-256"] = fingerprint
	}
	// Freeze language tools once per path. No attach or profiler execution occurs
	// here; missing dependencies fail before starting or populating business data.
	seen := map[string]bool{}
	for _, combination := range s.Manifest.Plan.Combinations {
		for _, program := range combination.Programs {
			if program.Load != config.LoadFactor || s.Manifest.Plan.Name == "cpu.scheduler" {
				continue
			}
			language, _ := config.Option(program.Args, "--language")
			if language != "java" && language != "python" {
				continue
			}
			value, ok := config.Option(program.Args, "--tool-path")
			if !ok {
				return fmt.Errorf("factor %s requires explicit --tool-path", program.Name)
			}
			dir, err := config.Render(value, map[string]string{"huatuo_dir": s.Manifest.Plan.Environment.HuatuoDir})
			if err != nil {
				return err
			}
			files := []string{"py-spy"}
			if language == "java" {
				files = []string{"bin/asprof", "lib/libasyncProfiler.so"}
			}
			for _, name := range files {
				path := filepath.Join(dir, name)
				if seen[path] {
					continue
				}
				hash, err := host.Fingerprint(path)
				if err != nil {
					return fmt.Errorf("language tool %s: %w", path, err)
				}
				seen[path] = true
				s.Manifest.Software[path+" SHA-256"] = hash
			}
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
	process *command.Process
	raw     string
	ready   time.Time
}

func (s *Session) Measure(ctx context.Context, sample *result.Sample, phase func(string) error) (err error) {
	if err = huatuo.CheckConflict(); err != nil {
		return err
	}
	p := s.Manifest.Plan
	raw := filepath.Join(s.Dir, sample.Raw)
	runtimeDir := filepath.Join(s.Dir, "runtime", s.Recorder.Attempt, fmt.Sprintf("c%d-r%d-%s", sample.Case, sample.Round, sample.Group))
	if err = os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	variables := map[string]string{"run_id": s.Manifest.ID, "round": strconv.Itoa(sample.Round), "huatuo_dir": p.Environment.HuatuoDir, "runtime_dir": runtimeDir, "run_dir": s.Dir, "redis_prefix": fmt.Sprintf("%s-c%d-r%d-%s-", s.Manifest.ID, sample.Case, sample.Round, sample.Group), "warmup_seconds": strconv.FormatInt(int64(p.Warmup/time.Second), 10), "duration_seconds": strconv.FormatInt(int64(p.Duration/time.Second), 10), "phase_seconds": strconv.FormatInt(int64(p.Duration/time.Second), 10), "capture_seconds": strconv.FormatInt(int64((p.Warmup+p.Duration)/time.Second)+120, 10)}
	engine := &container.Engine{Archive: s.Recorder, Round: sample.Round, Group: sample.Group, Raw: raw}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	variables["benchmark_bin"] = executable
	if p.Name == "cpu.scheduler" {
		if err = huatuo.PrepareScheduler(runtimeDir); err != nil {
			return err
		}
	}
	evaluation, err := openBusiness(s.Recorder, sample, variables, raw, &execution.Evaluation{
		Archive:     s.Recorder,
		Combination: p.Combinations[sample.Case-1],
		Sample:      sample,
		Variables:   variables,
		Raw:         raw,
		Engine:      engine,
	})
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err = errors.Join(err, evaluation.Close(cleanup))
	}()
	if err = phase("业务准备"); err != nil {
		return err
	}
	businessProcesses, err := evaluation.Prepare(ctx)
	if err != nil {
		return err
	}
	if err = phase("业务预热"); err != nil {
		return err
	}
	if err = evaluation.Warmup(ctx); err != nil {
		return err
	}
	var factors []factor
	defer func() {
		for i := len(factors) - 1; i >= 0; i-- {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			var stopErr error
			if p.Name == "cpu.scheduler" {
				stopErr = factors[i].process.Stop(cleanup, syscall.SIGTERM)
			} else {
				stopErr = huatuo.StopProfiler(cleanup, factors[i].process)
			}
			cancel()
			err = errors.Join(err, stopErr)
		}
	}()
	if sample.Group == "candidate" {
		for _, program := range p.Combinations[sample.Case-1].Programs {
			if program.Load != config.LoadFactor {
				continue
			}
			factorRaw := filepath.Join(raw, "factor", program.Name)
			if p.Name != "cpu.scheduler" {
				if err = huatuo.PrepareProfiler(s.Recorder, program, factorRaw); err != nil {
					return err
				}
			}
			process, startErr := command.Start(ctx, s.Recorder, program, variables, sample.Round, sample.Group, factorRaw)
			if startErr != nil {
				return startErr
			}
			factors = append(factors, factor{program: program, process: process, raw: factorRaw})
			if p.Name != "cpu.scheduler" {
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
			if err = phase("等待采样就绪"); err != nil {
				return err
			}
			if p.Name == "cpu.scheduler" {
				err = huatuo.WaitScheduler(ctx, s.Recorder, process, program, variables, factorRaw, sample.Round, sample.Group)
			} else {
				err = huatuo.WaitProfiler(ctx, process)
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
	if err = phase("正式测量"); err != nil {
		stopSampling()
		<-done
		return err
	}
	measured, measureErr := evaluation.Measure(loadCtx)
	stopSampling()
	observed := <-done
	saveErr := result.Save(filepath.Join(raw, "observation.json"), observed)
	if measureErr != nil || saveErr != nil || observed.Failure != "" {
		if observed.Failure != "" {
			measureErr = errors.Join(measureErr, errors.New(observed.Failure))
		}
		return errors.Join(measureErr, saveErr)
	}
	sample.Window = result.Window{Started: measured.Start, Finished: measured.Finish}
	sample.Metrics = measured.Metrics
	if err = s.align(sample, observed); err != nil {
		return err
	}
	for i := range factors {
		f := &factors[i]
		if f.ready.After(measured.Start) {
			return fmt.Errorf("factor %s started after measured interval", f.program.Name)
		}
		var evidence result.ProfileEvidence
		var err error
		if p.Name == "cpu.scheduler" {
			evidence, err = huatuo.VerifyScheduler(ctx, s.Recorder, f.process, f.program, variables, f.raw, sample.Round, sample.Group)
		}
		if err != nil {
			return err
		}
		cleanup, release := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		var stopErr error
		if p.Name == "cpu.scheduler" {
			stopErr = f.process.Stop(cleanup, syscall.SIGTERM)
		} else {
			stopErr = huatuo.StopProfiler(cleanup, f.process)
		}
		release()
		if stopErr != nil {
			return stopErr
		}
		if f.process.Finished.Before(measured.Finish) {
			return fmt.Errorf("factor %s ended before measured interval", f.program.Name)
		}

		if p.Name != "cpu.scheduler" {
			evidence, err = verifyProfile(f.raw, f.program.Name, businessProcesses, definitions[p.Name].symbols)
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

func verifyProfile(raw, name string, processes []host.Process, symbols []string) (result.ProfileEvidence, error) {
	evidence := result.ProfileEvidence{Program: name, Kind: "folded stacks"}
	for _, p := range processes {
		evidence.PIDs = append(evidence.PIDs, p.PID)
	}
	matched := false
	matchedPIDs := map[int]bool{}
	err := filepath.WalkDir(raw, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || (!strings.HasSuffix(path, ".folded") && !strings.HasSuffix(path, ".collapsed")) {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("profile output cannot be a symlink: %s", path)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		weight := uint64(0)
		for scanner.Scan() {
			stack, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
			if !ok {
				continue
			}
			// Folded stacks may contain spaces; the final token is the weight.
			line := strings.TrimSpace(scanner.Text())
			index := strings.LastIndexByte(line, ' ')
			if index < 0 {
				continue
			}
			stack, value = line[:index], line[index+1:]
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil || n == 0 {
				continue
			}
			if ^uint64(0)-weight < n {
				return fmt.Errorf("profile weight overflow")
			}
			weight += n
			_, frames, _ := strings.Cut(stack, ";")
			for _, symbol := range symbols {
				if strings.Contains(frames, symbol) {
					matched = true
					for _, process := range processes {
						if strings.Contains(stack, fmt.Sprintf("process %d;", process.PID)) {
							matchedPIDs[process.PID] = true
						}
					}
				}
			}
		}
		if err = scanner.Err(); err != nil {
			return err
		}
		if weight > 0 {
			evidence.Files = append(evidence.Files, path)
			evidence.Weight += weight
		}
		return nil
	})
	if err != nil {
		return evidence, err
	}
	if len(evidence.Files) == 0 || !matched {
		return evidence, fmt.Errorf("factor %s has no verified business stacks (%d files, weight %d) in %s; check PID namespace, attach permissions and symbol support", name, len(evidence.Files), evidence.Weight, raw)
	}
	if len(processes) > 1 && len(matchedPIDs) != len(processes) {
		return evidence, fmt.Errorf("factor %s did not produce business stacks for all %d processes", name, len(processes))
	}
	return evidence, nil
}

func (s *Session) align(sample *result.Sample, c capture) error {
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
	if duration <= 0 || duration < sample.Window.Finished.Sub(sample.Window.Started).Seconds()/2 || last.HostCPU < first.HostCPU || last.Switches < first.Switches {
		return fmt.Errorf("invalid resource sampling interval")
	}
	sample.Metrics["host CPU cores"] = float64(last.HostCPU-first.HostCPU) / s.ticks / duration
	sample.Metrics["host context switches/s"] = float64(last.Switches-first.Switches) / duration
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
		metrics := sample.Metrics
		if name != "business" {
			metrics = sample.Diagnostics
		}
		metrics[name+" CPU cores"] = float64(ticks) / s.ticks / duration
		metrics[name+" peak RSS MiB"] = float64(peak) / (1024 * 1024)
	}
	return nil
}
