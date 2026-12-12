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
		return fio.ValidateLegacy(p)
	}
	if p.Duration%time.Second != 0 || p.Warmup%time.Second != 0 {
		return fmt.Errorf("fio measurement windows require whole seconds")
	}
	return nil
}

func (s *session) measureIO(ctx context.Context, group *groupRun, phase func(string) error) (err error) {
	sample := group.Sample

	p := s.Manifest.Plan
	raw, variables := group.Raw, group.Variables
	variables["device"] = s.workspace.Device
	variables["runtime_dir"] = filepath.Join(s.Dir, "runtime")
	if err = s.workspace.Reset(ctx, sample); err != nil {
		return err
	}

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
		capture, startErr := group.Executor.Start(ctx, factor, group.Variables, factorRaw)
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
				inode, verifyErr := iotracing.Verify(raw, s.workspace.Device, s.workspace.Inodes[:c.Jobs])
				err = verifyErr
				if err == nil {
					sample.Evidence = fmt.Sprintf("采集覆盖 fio 窗口，命中设备 %s 的测试文件 inode %d", s.workspace.Device, inode)
				}
			}
		}()
		if err = iotracing.WaitReady(ctx, capture); err != nil {
			return err
		}
		if err = s.workspace.Measure(ctx, sample, loadgen, variables, phase); err != nil {
			return err
		}
		return capture.Alive()

	} else {
		sample.Evidence = "已核对无 Huatuo 测试进程"
	}
	return s.workspace.Measure(ctx, sample, loadgen, variables, phase)
}
