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
	directory string
	Device    string
	pools     map[string]*filePool
}

const ownerLink = ".sys-benchmark-run"

// DirectoryPrefix returns the target disk selected by the first workload.
// Validation checks that every case uses the same directory template.
func DirectoryPrefix(p config.Plan) string {
	if len(p.Combinations) == 0 {
		return ""
	}
	for _, prog := range p.Combinations[0].Programs {
		if prog.Load != config.LoadGenerator {
			continue
		}
		dir, _ := config.Option(prog.Args, "--directory")
		if filepath.IsAbs(dir) && filepath.Base(dir) == "{fio_dir}" {
			return filepath.Dir(dir)
		}
	}
	return ""
}

func (w *Workspace) DirectoryVariable(pool string) string {
	if DirectoryPrefix(w.Archive.Manifest.Plan) != "" {
		return filepath.Join("fio", pool)
	}
	return w.pools[pool].directory
}

// The link claims the shared path atomically and identifies its owning archive
// during recovery. An empty directory can be reused after interrupted setup.
func claimDirectory(root, archive string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		return false, err
	}
	err := os.Mkdir(root, 0700)
	created := err == nil
	if !created {
		if !errors.Is(err, os.ErrExist) {
			return false, err
		}
		info, err := os.Lstat(root)
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("invalid fio directory %s", root)
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return false, err
		}
		if len(entries) != 0 {
			return false, fmt.Errorf("fio directory is not empty: %s", root)
		}
	}
	return created, os.Symlink(archive, filepath.Join(root, ownerLink))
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
	prefix := DirectoryPrefix(m.Plan)
	if prefix != "" {
		w.directory = filepath.Join(prefix, "fio")
	} else {
		w.directory = filepath.Join(w.Archive.Dir, "runtime", "fio")
		if err := os.MkdirAll(filepath.Dir(w.directory), 0700); err != nil {
			return err
		}
		if err := os.Mkdir(w.directory, 0700); err != nil {
			return err
		}
	}
	m.Resources["private_root"] = w.directory
	m.Resources["fio_pool_jobs"] = strconv.Itoa(maximum)
	delete(m.Resources, "fio_root_created")
	if err := measurement.Save(filepath.Join(w.Archive.Dir, "manifest.json"), m); err != nil {
		return err
	}
	if prefix != "" {
		created, err := claimDirectory(w.directory, w.Archive.Dir)
		if err != nil {
			return err
		}
		m.Resources["fio_root_created"] = strconv.FormatBool(created)
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(w.directory, &fs); err != nil {
		return err
	}
	if fs.Bavail*uint64(fs.Bsize) < uint64(maximum)*2*jobFileSize {
		return fmt.Errorf("insufficient space for two pools of %d fio files", maximum)
	}
	var err error
	w.Device, err = w.ArchiveOutput(ctx, []string{"findmnt", "-n", "-o", "MAJ:MIN", "--target", w.directory})
	if err != nil {
		return err
	}
	m.Resources["device"] = w.Device
	m.Resources["测试文件"] = fmt.Sprintf("宿主机普通文件，读写分池，每 job %d MiB；每个样本覆写并逐文件 fsync", jobFileSize>>20)
	m.Software["测试文件系统"], err = w.ArchiveOutput(ctx, []string{"findmnt", "-n", "-o", "SOURCE,FSTYPE,OPTIONS", "--target", w.directory})
	if err != nil {
		return err
	}
	m.Resources["fio_job_bytes"] = strconv.Itoa(jobFileSize)
	m.Resources["启动时序"] = fmt.Sprintf("末次 fsync 后 %s 启动 fio，允许迟到 %s", launchInterval, launchTolerance)
	w.pools = make(map[string]*filePool)
	for _, name := range []string{"read", "write"} {
		pool := &filePool{
			directory: filepath.Join(w.directory, name),
			inodes:    make([]uint64, maximum),
		}
		if err := os.Mkdir(pool.directory, 0700); err != nil {
			return err
		}
		initial := measurement.FioPreparation{Inodes: pool.inodes}
		if err := pool.overwrite(ctx, &initial, true); err != nil {
			return err
		}
		w.pools[name] = pool
	}

	return measurement.Save(filepath.Join(w.Archive.Dir, "manifest.json"), m)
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
	name := "write"
	mode, _, _ := strings.Cut(c.Mode, ":")
	if mode == "read" || mode == "randread" {
		name = "read"
	}
	pool := w.pools[name]
	prep := &measurement.FioPreparation{
		Pool:        name,
		Inodes:      make([]uint64, c.Jobs),
		BytesPerJob: jobFileSize,
		Started:     time.Now(),
	}
	sample.Preparation = prep
	if err := pool.overwrite(ctx, prep, false); err != nil {
		return err
	}

	prep.Scheduled = prep.Finished.Add(launchInterval)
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
	required := map[string]string{
		"--size":                strconv.Itoa(jobFileSize),
		"--directory":           w.pools[sample.Preparation.Pool].directory,
		"--output":              filepath.Join(variables["raw_dir"], "fio.json"),
		"--output-format":       "json",
		"--randseed":            strconv.Itoa(sample.Round),
		"--filename_format":     "job.$jobnum",
		"--cpus_allowed":        cpu,
		"--cpus_allowed_policy": "split",
		"--allow_file_create":   "0",
	}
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
	if err = phase("waiting for fio start"); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(sample.Preparation.Scheduled)):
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
	prep := sample.Preparation
	prep.FioStarted = process.Started
	prep.LaunchDelay = process.Started.Sub(prep.Scheduled)
	if prep.LaunchDelay > launchTolerance {
		sample.InvalidReason = fmt.Sprintf("fio 启动迟到 %s，超过 %s", prep.LaunchDelay, launchTolerance)
	}
	if err = phase("fio warmup"); err != nil {
		stop, release := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer release()
		return errors.Join(err, process.Stop(stop, syscall.SIGTERM))
	}
	timer := time.NewTimer(time.Until(process.Started.Add(p.Warmup)))
	defer timer.Stop()
	select {
	case <-bounded.Done():
		return process.Wait(bounded)
	case <-timer.C:
	}
	if err = phase("fio measurement"); err != nil {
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
