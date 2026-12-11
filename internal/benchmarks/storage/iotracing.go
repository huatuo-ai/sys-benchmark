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

package storage

import (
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
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/huatuo"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/fio"
)

func Defaults() config.Plan {
	plan := config.Plan{
		Name:        "iotracing",
		Revision:    4,
		StorageMode: config.StorageHostFile,
		Tool:        "fio",
		Rounds:      3,
		Order:       "swap_each_round",
		Warmup:      2 * time.Second,
		Duration:    15 * time.Second,
		Args:        []string{"--ioengine=libaio", "--direct=1"},
	}
	var concurrencyCases []config.IOCase
	for _, mode := range []string{"read", "write", "randread", "randwrite"} {
		depth, jobs := 16, 4
		if strings.HasPrefix(mode, "rand") {
			depth, jobs = 256, 1
		}
		fioCase := func(block string, depth, jobs int) config.IOCase {
			return config.IOCase{
				Mode:  mode,
				Block: block,
				Depth: depth,
				Jobs:  jobs,
				Options: []string{
					"--rw=" + mode, "--bs=" + block,
					"--iodepth=" + strconv.Itoa(depth), "--numjobs=" + strconv.Itoa(jobs),
				},
			}
		}
		for _, block := range []string{"4k", "16k", "64k", "256k", "1m"} {
			plan.Cases = append(plan.Cases, fioCase(block, depth, jobs))
		}
		// Both 4 KiB sweeps share the reference case already in the block-size sweep.
		for _, n := range []int{1, 2, 4, 8, 16} {
			if n != jobs {
				concurrencyCases = append(concurrencyCases, fioCase("4k", depth, n))
			}
		}
		for _, n := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256} {
			if n != depth {
				concurrencyCases = append(concurrencyCases, fioCase("4k", n, jobs))
			}
		}
	}
	plan.Cases = append(plan.Cases, concurrencyCases...)
	return plan
}

type Session struct {
	*result.Recorder
	workspace *fio.Workspace
}

func Validate(p config.Plan) error {
	if p.StorageMode == config.StorageLoop {
		return fmt.Errorf("loop mode is retired; use host files")
	}
	if p.Legacy {
		return fio.ValidateLegacy(p)
	}
	if p.Duration%time.Second != 0 || p.Warmup%time.Second != 0 {
		return fmt.Errorf("fio measurement windows require whole seconds")
	}
	return nil
}

func (s *Session) Prepare(ctx context.Context) error {
	if err := huatuo.CheckConflict(); err != nil {
		return err
	}
	for _, p := range s.Manifest.Plan.Programs {
		tool, err := config.Render(p.Tool, map[string]string{"huatuo_dir": s.Manifest.Plan.Environment.HuatuoDir})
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
		s.Manifest.Software[p.Name+" SHA-256"] = fingerprint
		switch name := filepath.Base(binary); name {
		case "fio", "iotracing":
			s.Manifest.Software[name] = host.CommandOutput(ctx, binary, "--version")
		}
	}
	s.workspace = &fio.Workspace{Archive: s.Recorder}
	return s.workspace.Prepare(ctx)
}

func (s *Session) Measure(ctx context.Context, sample *result.Sample, phase func(string) error) (err error) {
	if err = huatuo.CheckConflict(); err != nil {
		return err
	}
	p := s.Manifest.Plan
	raw := filepath.Join(s.Dir, sample.Raw)
	if err = os.MkdirAll(raw, 0700); err != nil {
		return err
	}
	if err = s.workspace.Reset(ctx, sample); err != nil {
		return err
	}
	variables := map[string]string{"run_id": s.Manifest.ID, "round": strconv.Itoa(sample.Round), "huatuo_dir": p.Environment.HuatuoDir, "runtime_dir": filepath.Join(s.Dir, "runtime"), "raw_dir": raw, "warmup_seconds": strconv.FormatInt(int64(p.Warmup/time.Second), 10), "duration_seconds": strconv.FormatInt(int64(p.Duration/time.Second), 10), "phase_seconds": strconv.FormatInt(int64(p.Duration/time.Second), 10), "capture_seconds": strconv.FormatInt(int64((p.Warmup+p.Duration)/time.Second)+120, 10), "device": s.workspace.Device, "run_dir": s.Dir}
	var loadgen, factor config.Program
	for _, program := range p.Combinations[sample.Case-1].Programs {
		if program.Load == config.LoadGenerator {
			loadgen = program
		}
		if program.Load == config.LoadFactor {
			factor = program
		}
	}
	if sample.Group == "candidate" {
		if err = phase("等待 iotracing 就绪"); err != nil {
			return err
		}
		factorRaw := filepath.Join(raw, "factor")
		capture, startErr := command.Start(ctx, s.Recorder, factor, variables, sample.Round, sample.Group, factorRaw)
		if startErr != nil {
			return startErr
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			stopErr := capture.Stop(cleanup, syscall.SIGTERM)
			err = errors.Join(err, stopErr)
			if err == nil {
				path := filepath.Join(raw, "iotracing.json")
				if linkErr := os.Link(capture.Stdout, path); linkErr != nil {
					err = linkErr
					return
				}
				c := p.Cases[sample.Case-1]
				inode, verifyErr := huatuo.Verify(raw, s.workspace.Device, s.workspace.Inodes[:c.Jobs])
				err = verifyErr
				if err == nil {
					sample.Evidence = fmt.Sprintf("采集覆盖 fio 窗口，命中设备 %s 的测试文件 inode %d", s.workspace.Device, inode)
				}
			}
		}()
		ready, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			if err = capture.Alive(); err != nil {
				return err
			}
			data, readErr := os.ReadFile(capture.Stderr)
			if readErr != nil {
				return readErr
			}
			if strings.Contains("\n"+string(data), "\niotracing: capture ready\n") {
				break
			}
			select {
			case <-ready.Done():
				return fmt.Errorf("waiting for iotracing readiness: %w", ready.Err())
			case <-tick.C:
			}
		}
	} else {
		sample.Evidence = "已核对无 Huatuo 测试进程"
	}
	return s.workspace.Measure(ctx, sample, loadgen, variables, phase)
}
