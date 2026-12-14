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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/fio"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/iotracing"
)

func validateFio(p config.Plan) error {
	if p.StorageMode == config.StorageLoop {
		return fmt.Errorf("loop mode is retired; use host files")
	}
	if p.Legacy {
		if err := fio.ValidateLegacy(p); err != nil {
			return err
		}
	}
	if p.Duration%time.Second != 0 || p.Warmup%time.Second != 0 {
		return fmt.Errorf("fio measurement windows require whole seconds")
	}
	prefix := fio.DirectoryPrefix(p)
	if strings.ContainsAny(prefix, "{}:") {
		return fmt.Errorf("fio --directory requires a single, literal directory prefix: %q", prefix)
	}
	directory := filepath.Join(prefix, "{fio_dir}")
	for _, combination := range p.Combinations {
		for _, program := range combination.Programs {
			if program.Load != config.LoadGenerator {
				continue
			}
			if value, _ := config.Option(program.Args, "--directory"); value != directory {
				return fmt.Errorf("invalid fio --directory %q: use {fio_dir} or the same /path/{fio_dir} for all cases", value)
			}
			if p.Legacy {
				continue
			}
			if size, _ := config.Option(program.Args, "--size"); size != "{fio_job_bytes}" {
				return fmt.Errorf("fio --size must equal {fio_job_bytes} for paired file preparation")
			}
			// These options can redirect I/O away from the files or ranges we prepare.
			for _, option := range []string{"--filename", "--opendir", "--offset", "--offset_increment", "--offset_align", "--filesize", "--file_append", "--nrfiles", "--unlink", "--unlink_each_loop", "--fill_device", "--fill_fs"} {
				if _, ok := config.Option(program.Args, option); ok {
					return fmt.Errorf("fio option %s conflicts with paired file preparation", option)
				}
			}
		}
	}

	return nil
}

func (s *session) measureIO(ctx context.Context, group *groupRun, phase func(string) error) (err error) {
	sample := group.Sample

	p := s.Manifest.Plan
	raw, variables := group.Raw, group.Variables
	variables["device"] = s.workspace.Device
	variables["runtime_dir"] = filepath.Join(s.Dir, "runtime")
	if err = phase("rewrite and sync fio files"); err != nil {
		return err
	}
	if err = s.workspace.Reset(ctx, sample); err != nil {
		return err
	}

	prep := sample.Preparation
	variables["fio_dir"] = s.workspace.DirectoryVariable(prep.Pool)
	variables["fio_job_bytes"] = strconv.FormatInt(prep.BytesPerJob, 10)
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
		if err = phase("waiting for iotracing"); err != nil {
			return err
		}
		factorRaw := filepath.Join(raw, "factor")
		capture, startErr := group.Executor.Start(ctx, factor, group.Variables, factorRaw)
		if startErr != nil {
			return startErr
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			if err == nil && sample.InvalidReason == "" {
				if aliveErr := capture.Alive(); aliveErr != nil {
					sample.InvalidReason = aliveErr.Error()
				}
			}
			stopErr := capture.Stop(cleanup, syscall.SIGTERM)
			err = errors.Join(err, stopErr)
			if err == nil {
				path := filepath.Join(raw, "iotracing.json")
				if linkErr := os.Link(capture.Stdout, path); linkErr != nil {
					err = linkErr
					return
				}
				if sample.InvalidReason != "" {
					return
				}
				inode, verifyErr := iotracing.Verify(raw, s.workspace.Device, prep.Inodes)
				if verifyErr != nil {
					sample.InvalidReason = verifyErr.Error()
				} else {
					sample.Evidence = fmt.Sprintf("采集覆盖 fio 窗口，命中设备 %s 的测试文件 inode %d", s.workspace.Device, inode)
				}
			}
		}()
		ready, cancel := context.WithDeadline(ctx, prep.Scheduled)
		defer cancel()
		err = iotracing.WaitReady(ready, capture)
		prep.TracerReady = time.Now()
		if ctx.Err() == nil && (errors.Is(err, context.DeadlineExceeded) || (err == nil && prep.TracerReady.After(prep.Scheduled))) {
			sample.InvalidReason = "未在统一启动时间前确认 iotracing 就绪"
			return nil
		}
		if err != nil {
			return err
		}
	} else {
		sample.Evidence = "已核对无 Huatuo 测试进程"
	}
	return s.workspace.Measure(ctx, sample, loadgen, variables, phase)
}
