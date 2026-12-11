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

// Package execution owns service lifetimes and the JSON loadgen process boundary.
package execution

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/command"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/container"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

type Evaluation struct {
	Archive     *result.Recorder
	Combination config.Combination
	Sample      *result.Sample
	Variables   map[string]string
	Raw         string
	Engine      *container.Engine
	Servers     map[string]*container.Instance
	Client      config.Program
}

func (e *Evaluation) StartServers(ctx context.Context) error {
	if err := e.Engine.CreateNetwork(ctx); err != nil {
		return err
	}
	e.Servers = map[string]*container.Instance{}
	clients := 0
	for _, p := range e.Combination.Programs {
		switch p.Load {
		case config.LoadServer:
			if p.Tool != "docker" {
				return fmt.Errorf("business adapter requires Docker servers: %s", p.Name)
			}
			c, err := e.Engine.Create(ctx, p, e.Variables, filepath.Join(e.Raw, "server", p.Name))
			if err != nil {
				return err
			}
			e.Servers[p.Name] = c
			if err = c.Start(ctx); err != nil {
				return err
			}
			if c.Identity.PID <= 0 || c.IP == "" {
				return fmt.Errorf("server %s exited or has no bridge address", p.Name)
			}
		case config.LoadGenerator:
			clients++
			e.Client = p
		}
	}
	if clients != 1 || len(e.Servers) == 0 || e.Client.Tool == "docker" {
		return fmt.Errorf("JSON adapter requires Docker server(s) and one native loadgen")
	}
	return nil
}

// Business selects actual runtime processes rather than an image entrypoint.
func (e *Evaluation) Business(ctx context.Context, server, contains string) ([]host.Process, error) {
	c, ok := e.Servers[server]
	if !ok {
		return nil, fmt.Errorf("missing business server %s", server)
	}
	startup, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var processes []host.Process
	for {
		var err error
		processes, err = host.ProcessTree(c.Identity, contains)
		if err != nil {
			return nil, err
		}
		if len(processes) == 1 {
			break
		}
		if len(processes) > 1 {
			return nil, fmt.Errorf("server %s requires one business process (%s), found %d", server, contains, len(processes))
		}
		select {
		case <-startup.Done():
			return nil, fmt.Errorf("server %s business process readiness: %w", server, startup.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	e.Variables["server_host"] = c.IP
	e.Variables["workload_pid"] = strconv.Itoa(processes[0].PID)
	if err := result.Save(filepath.Join(e.Raw, "business-processes.json"), processes); err != nil {
		return nil, err
	}
	return processes, nil
}

func (e *Evaluation) RunPhase(ctx context.Context, phase string, duration time.Duration) (result.Measurement, error) {
	var measured result.Measurement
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
	process, err := command.Start(bounded, e.Archive, e.Client, values, e.Sample.Round, e.Sample.Group, raw)
	if err != nil {
		return measured, err
	}
	if err = process.Wait(bounded); err != nil {
		return measured, err
	}
	if err = result.Load(output, &measured); err != nil {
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

func (e *Evaluation) Warmup(ctx context.Context) error {
	if e.Archive.Manifest.Plan.Warmup == 0 {
		return nil
	}
	_, err := e.RunPhase(ctx, "warmup", e.Archive.Manifest.Plan.Warmup)
	return err
}

func (e *Evaluation) Measure(ctx context.Context) (result.Measurement, error) {
	return e.RunPhase(ctx, "measure", e.Archive.Manifest.Plan.Duration)
}

func (e *Evaluation) Close(ctx context.Context) error {
	// Cleanup validates resource labels and reverses acquisition order, including
	// a partially started service. Logs survive even when Prepare fails.
	return container.Cleanup(ctx, e.Archive)
}

// SaveAsset archives exactly the source that was mounted into a business image.
func (e *Evaluation) SaveAsset(name string, source []byte) error {
	if err := os.MkdirAll(e.Raw, 0700); err != nil {
		return err
	}
	dir := e.Variables["runtime_dir"]
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, name), source, 0644); err != nil {
		return err
	}
	path := filepath.Join(e.Raw, name)
	if err := os.WriteFile(path, source, 0600); err != nil {
		return err
	}
	hash, err := host.Fingerprint(path)
	if err != nil {
		return err
	}
	e.Archive.Manifest.Software[name+" SHA-256"] = hash
	return result.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest)
}

// Validate binds explicit server names and the product loadgen command at config
// time. Server names are endpoint references; load still determines participation.
func Validate(p config.Plan, kind string, servers []string) error {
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
				if program.Tool != "{benchmark_bin}" || len(program.Args) < 2 || program.Args[0] != "load" || program.Args[1] != kind {
					return fmt.Errorf("%s loadgen requires tool {benchmark_bin}, args [load, %s, ...]", kind, kind)
				}
			}
		}
		if clients != 1 || len(found) != len(servers) {
			return fmt.Errorf("%s requires one loadgen and servers %v", kind, servers)
		}
		for _, name := range servers {
			if !found[name] {
				return fmt.Errorf("%s requires server %s", kind, name)
			}
		}
	}
	return nil
}
