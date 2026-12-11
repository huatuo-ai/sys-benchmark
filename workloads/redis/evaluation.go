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

package redis

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"syscall"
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
	Processes   []host.Process
	Client      config.Program
	database    Database
	native      *command.Process
	docker      *container.Instance
}

func (e *Evaluation) Prepare(ctx context.Context) ([]host.Process, error) {
	var server config.Program
	servers, clients := 0, 0
	for _, p := range e.Combination.Programs {
		switch p.Load {
		case config.LoadServer:
			server = p
			servers++
		case config.LoadGenerator:
			e.Client = p
			clients++
		}
	}
	if servers != 1 || clients != 1 {
		return nil, fmt.Errorf("Redis profiling requires one server and one memtier loadgen")
	}
	if server.Tool == "docker" || e.Client.Tool == "docker" {
		if err := e.Engine.CreateNetwork(ctx); err != nil {
			return nil, err
		}
	}
	startup, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	address := "127.0.0.1"
	if server.Tool == "docker" {
		instance, err := e.Engine.Create(startup, server, e.Variables, filepath.Join(e.Raw, "server"))
		if err != nil {
			return nil, err
		}
		e.docker = instance
		if err = instance.Start(startup); err != nil {
			return nil, err
		}
		if instance.IP == "" || instance.Identity.PID <= 0 {
			return nil, fmt.Errorf("Redis container has no local process or address")
		}
		address = instance.IP
		e.Processes = []host.Process{instance.Identity}
	} else {
		process, err := command.Start(startup, e.Archive, server, e.Variables, e.Sample.Round, e.Sample.Group, filepath.Join(e.Raw, "server"))
		if err != nil {
			return nil, err
		}
		e.native = process
		e.Processes = []host.Process{process.Identity}
	}
	if e.Processes[0].PID <= 0 {
		return nil, fmt.Errorf("could not identify Redis business process")
	}
	e.Variables["workload_pid"] = strconv.Itoa(e.Processes[0].PID)
	e.Variables["redis_host"] = address
	if e.Client.Tool == "docker" && server.Tool == "docker" {
		e.Variables["redis_host"] = server.Name
	}
	e.Variables["raw_dir"] = filepath.Join(e.Raw, "measure")
	cpu, err := host.CPUSet(e.Client.CPUs)
	if err != nil {
		return nil, err
	}
	e.Variables["program_cpus"] = cpu
	var args []string
	for _, arg := range e.Client.Args {
		value, err := config.Render(arg, e.Variables)
		if err != nil {
			return nil, err
		}
		args = append(args, value)
	}
	port, ok := config.Option(args, "--port")
	if !ok {
		port = "6379"
	}
	d, err := Describe(args, net.JoinHostPort(address, port))
	if err != nil {
		return nil, err
	}
	e.database = d
	if err = d.Ready(startup); err != nil {
		return nil, err
	}
	if err = d.Prepare(ctx); err != nil {
		return nil, err
	}
	return e.Processes, nil
}

func (e *Evaluation) Warmup(ctx context.Context) error {
	if e.Archive.Manifest.Plan.Warmup == 0 {
		return nil
	}
	e.Variables["phase_seconds"] = strconv.FormatInt(int64(e.Archive.Manifest.Plan.Warmup/time.Second), 10)
	_, err := Run(ctx, e.Archive, e.Engine, e.Client, e.Variables, e.Sample.Round, e.Sample.Group, filepath.Join(e.Raw, "warmup"), Warmup)
	return err
}

func (e *Evaluation) Measure(ctx context.Context) (result.Measurement, error) {
	e.Variables["phase_seconds"] = strconv.FormatInt(int64(e.Archive.Manifest.Plan.Duration/time.Second), 10)
	return Run(ctx, e.Archive, e.Engine, e.Client, e.Variables, e.Sample.Round, e.Sample.Group, filepath.Join(e.Raw, "measure"), MeasurementPhase)
}

func (e *Evaluation) Close(ctx context.Context) error {
	var err error
	if e.docker != nil {
		err = e.docker.Stop(ctx)
	}
	if e.native != nil {
		err = errors.Join(err, e.native.Stop(ctx, syscall.SIGTERM))
	}
	return errors.Join(err, container.Cleanup(ctx, e.Archive))
}
