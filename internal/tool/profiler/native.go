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

package profiler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

// Stop recognizes the profiler CLI's flushed, signal-driven cancellation
// (exit 1). Other exit failures and any archive-write failure remain errors.
func Stop(ctx context.Context, process *execution.Process) error {
	err := process.Stop(ctx, syscall.SIGINT)
	if err == nil {
		return nil
	}
	stderr, readErr := os.ReadFile(process.Stderr)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	stdout, readErr := os.ReadFile(process.Stdout)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if path, ok := config.Option(process.Argv, "--log-file"); ok && path != "stdout" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(process.Stdout), path)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		stdout = append(stdout, data...)
	}
	if !strings.Contains(string(stdout), "data reading loop ended") || !strings.HasSuffix(strings.TrimSpace(string(stderr)), "Error: context canceled") {
		return err
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}
	var failures []error
	for _, failure := range joined.Unwrap() {
		exit, ok := failure.(*exec.ExitError)
		if ok && exit.ExitCode() == 1 {
			continue
		}
		failures = append(failures, failure)
	}
	return errors.Join(failures...)
}

// Prepare supplies the native profiler's existing relative bpf/ ABI.
// Each invocation receives the exact object it uses, with its checksum archived.
func Prepare(rec *measurement.Archive, program config.Program, raw string) error {
	language, _ := config.Option(program.Args, "--language")
	if language != "c" && language != "go" {
		return nil
	}
	mode, ok := config.Option(program.Args, "--cpu-mode")
	if !ok {
		mode = "oncpu"
	}
	if mode != "oncpu" && mode != "offcpu" {
		return fmt.Errorf("unsupported native CPU mode %s", mode)
	}
	name := "native_" + mode + "_profiler.o"
	source := filepath.Join(rec.Manifest.Plan.Environment.EvaluatedToolDir, "bpf", name)
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	dir := filepath.Join(raw, "bpf")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if err = os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	hash, err := host.Fingerprint(path)
	if err != nil {
		return err
	}
	rec.Manifest.Software[name+" SHA-256"] = hash
	return measurement.Save(filepath.Join(rec.Dir, "manifest.json"), rec.Manifest)
}

func WaitReady(ctx context.Context, p *execution.Process) error {
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := p.Alive(); err != nil {
			return err
		}
		data, err := os.ReadFile(p.Stderr)
		if err != nil {
			return err
		}
		stdout, err := os.ReadFile(p.Stdout)
		if err != nil {
			return err
		}
		if path, ok := config.Option(p.Argv, "--log-file"); ok && path != "stdout" {
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(p.Stdout), path)
			}
			content, err := os.ReadFile(path)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			stdout = append(stdout, content...)
		}
		if strings.Contains(string(data)+string(stdout), "data reading loop started") {
			return nil
		}
		select {
		case <-ready.Done():
			return fmt.Errorf("profiler readiness: %w; see %s", ready.Err(), p.Stderr)
		case <-tick.C:
		}
	}
}
