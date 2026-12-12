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

package fio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

type Workspace struct {
	Archive   *measurement.Archive
	Directory string
	Device    string
	Inodes    []uint64
}

func (w *Workspace) Prepare(ctx context.Context) error {
	m := w.Archive.Manifest
	m.Skipped = map[int]string{}
	maximum := 0
	for i, c := range m.Plan.Combinations {
		for _, p := range c.Programs {
			if p.Load == config.LoadGenerator {
				cpus, err := host.CPUSet(p.CPUs)
				if err != nil {
					return err
				}
				allowed := strings.Split(cpus, ",")
				ioCase := m.Plan.Cases[i]
				if ioCase.Jobs > len(allowed) {
					m.Skipped[i+1] = fmt.Sprintf("CPU 数不足（需要 %d，可用 %d）", ioCase.Jobs, len(allowed))
					continue
				}
				maximum = max(maximum, ioCase.Jobs)
			}
		}
	}
	if maximum == 0 {
		return nil
	}
	w.Directory = filepath.Join(w.Archive.Dir, "runtime", "fio")
	if err := os.MkdirAll(filepath.Dir(w.Directory), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(w.Directory, 0700); err != nil {
		return err
	}
	m.Resources["private_root"] = w.Directory
	if err := measurement.Save(filepath.Join(w.Archive.Dir, "manifest.json"), m); err != nil {
		return err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(w.Directory, &fs); err != nil {
		return err
	}
	if fs.Bavail*uint64(fs.Bsize) < uint64(maximum)*jobFileSize {
		return fmt.Errorf("insufficient free space for %d fio files", maximum)
	}
	var err error
	w.Device, err = w.ArchiveOutput(ctx, []string{"findmnt", "-n", "-o", "MAJ:MIN", "--target", w.Directory})
	if err != nil {
		return err
	}
	m.Resources["device"] = w.Device
	m.Resources["测试文件"] = fmt.Sprintf("宿主机普通文件，每个 job 独立预写 %d MiB，两组写入前恢复初始状态", jobFileSize>>20)
	m.Software["测试文件系统"], err = w.ArchiveOutput(ctx, []string{"findmnt", "-n", "-o", "SOURCE,FSTYPE,OPTIONS", "--target", w.Directory})
	if err != nil {
		return err
	}
	w.Inodes = make([]uint64, maximum)
	return errors.Join(prepareFiles(ctx, w.Directory, w.Inodes), measurement.Save(filepath.Join(w.Archive.Dir, "manifest.json"), m))
}

func (w *Workspace) ArchiveOutput(ctx context.Context, argv []string) (string, error) {
	if err := w.Archive.AddCommand(0, "", argv); err != nil {
		return "", err
	}
	var buffer bytes.Buffer
	_, err := execution.Run(ctx, argv, &buffer, &buffer)
	output := buffer.Bytes()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", argv[0], err, output)
	}
	return strings.TrimSpace(string(output)), nil
}

func (w *Workspace) Reset(ctx context.Context, sample *measurement.Sample) error {
	c := w.Archive.Manifest.Plan.Cases[sample.Case-1]
	if strings.Contains(c.Mode, "write") || strings.Contains(c.Mode, "rw") || strings.Contains(c.Mode, "trim") {
		return prepareFiles(ctx, w.Directory, w.Inodes[:c.Jobs])
	}
	return nil
}

func (w *Workspace) Measure(ctx context.Context, sample *measurement.Sample, program config.Program, variables map[string]string, phase func(string) error) error {
	p := w.Archive.Manifest.Plan
	cpu, err := host.CPUSet(program.CPUs)
	if err != nil {
		return err
	}
	values := make(map[string]string, len(variables)+2)
	for k, v := range variables {
		values[k] = v
	}
	values["program_cpus"] = cpu
	var args []string
	for _, arg := range program.Args {
		rendered, err := config.Render(arg, values)
		if err != nil {
			return err
		}
		args = append(args, rendered)
	}
	required := map[string]string{"--directory": w.Directory, "--output": filepath.Join(variables["raw_dir"], "fio.json"), "--output-format": "json", "--randseed": strconv.Itoa(sample.Round), "--filename_format": "job.$jobnum", "--cpus_allowed": cpu, "--cpus_allowed_policy": "split", "--allow_file_create": "0"}
	for name, expected := range required {
		value, ok := config.Option(args, name)
		if !ok || value != expected {
			return fmt.Errorf("fio %s must equal %q for this paired experiment", name, expected)
		}
	}
	for name, expected := range map[string]time.Duration{"--runtime": p.Duration, "--ramp_time": p.Warmup} {
		value, ok := config.Option(args, name)
		if !ok {
			return fmt.Errorf("fio %s is required", name)
		}
		duration, err := time.ParseDuration(value)
		if err != nil {
			seconds, e := strconv.ParseInt(value, 10, 64)
			if e != nil || seconds < 0 {
				return fmt.Errorf("invalid fio %s", name)
			}
			duration = time.Duration(seconds) * time.Second
		}
		if duration != expected {
			return fmt.Errorf("fio %s=%s conflicts with configured window %s", name, value, expected)
		}
	}
	if err = phase("fio 预热"); err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, p.Warmup+p.Duration+90*time.Second)
	defer cancel()
	process, err := (&execution.Executor{
		Archive: w.Archive,
		Round:   sample.Round,
		Group:   sample.Group,
	}).Start(bounded, program, variables, variables["raw_dir"])
	if err != nil {
		return err
	}
	timer := time.NewTimer(p.Warmup)
	defer timer.Stop()
	select {
	case <-bounded.Done():
		return process.Wait(bounded)
	case <-timer.C:
	}
	if err = phase("fio 正式采样"); err != nil {
		stop, release := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer release()
		return errors.Join(err, process.Stop(stop, syscall.SIGTERM))
	}
	if err = process.Wait(bounded); err != nil {
		return err
	}
	sample.Window = measurement.Window{
		Started:  process.Started.Add(p.Warmup),
		Finished: process.Finished,
	}
	sample.Metrics, err = Parse(filepath.Join(variables["raw_dir"], "fio.json"), p.Duration)
	return err
}
