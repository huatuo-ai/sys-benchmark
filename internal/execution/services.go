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

// Package execution owns native processes, containers, and runtime resource lifetimes.
package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

type Services struct {
	Archive     *measurement.Archive
	Combination config.Combination
	Sample      *measurement.Sample
	Variables   map[string]string
	Raw         string
	Executor    *Executor
	Servers     map[string]*Instance
	Client      config.Program
}

func (e *Services) StartServers(ctx context.Context) error {
	if err := e.Executor.CreateNetwork(ctx); err != nil {
		return err
	}
	e.Servers = map[string]*Instance{}
	clients := 0
	for _, p := range e.Combination.Programs {
		switch p.Load {
		case config.LoadServer:
			if p.Tool != "docker" {
				return fmt.Errorf("business adapter requires Docker servers: %s", p.Name)
			}
			c, err := e.Executor.Create(ctx, p, e.Variables, filepath.Join(e.Raw, "server", p.Name))
			if err != nil {
				return err
			}
			for role, name := range e.Archive.Manifest.Plan.Services {
				if name == p.Name {
					e.Servers[role] = c
				}
			}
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
func (e *Services) Business(ctx context.Context, server, contains string) ([]host.Process, error) {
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
	if err := measurement.Save(filepath.Join(e.Raw, "business-processes.json"), processes); err != nil {
		return nil, err
	}
	return processes, nil
}

func (e *Services) Close(ctx context.Context) error {
	var failures []error
	seen := make(map[string]bool)
	for _, instance := range e.Servers {
		if seen[instance.ID] {
			continue
		}
		seen[instance.ID] = true
		failures = append(failures, instance.Stop(ctx))
	}
	return errors.Join(append(failures, CleanupContainers(ctx, e.Archive))...)

}

// SaveAsset archives exactly the source that was mounted into a business image.
func (e *Services) SaveAsset(name string, source []byte) error {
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
	return measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest)
}
