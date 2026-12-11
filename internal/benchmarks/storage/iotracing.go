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
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/huatuo"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/internal/workload"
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
	fileDir    string
	fileInodes []uint64
	fio        string
	tracer     string
	object     string
	device     string
	cpus       []string
}

func (s *Session) Prepare(ctx context.Context) error {
	m := s.Manifest
	env := m.Plan.Environment
	tools := []string{"fio", "findmnt"}
	switch m.Plan.StorageMode {
	case config.StorageHostFile:
	case config.StorageLoop:
		if _, err := os.Stat("/dev/loop-control"); err != nil {
			return fmt.Errorf("loop preflight: %w", err)
		}
		tools = append(tools, "mount", "umount", "losetup", "mkfs.ext4")
	default:
		return fmt.Errorf("unknown iotracing storage_mode %q", m.Plan.StorageMode)
	}

	for _, tool := range tools {
		path, err := exec.LookPath(tool)
		if err != nil {
			return err
		}
		if tool == "fio" {
			s.fio = path
		}
	}
	s.tracer = filepath.Join(env.HuatuoDir, "bin", "iotracing")
	s.object = filepath.Join(env.HuatuoDir, "bpf", "iotracing.o")
	for _, p := range []string{s.tracer, s.object, s.fio} {
		sum, err := host.Fingerprint(p)
		if err != nil {
			return err
		}
		m.Software[filepath.Base(p)+" SHA-256"] = sum
	}
	m.Software["fio"] = host.CommandOutput(ctx, s.fio, "--version")
	if !strings.HasPrefix(m.Software["fio"], "fio-") {
		return fmt.Errorf("expected Flexible I/O Tester, found %s", m.Software["fio"])
	}
	m.Software["iotracing"] = host.CommandOutput(ctx, s.tracer, "--version")
	if err := huatuo.CheckConflict(); err != nil {
		return err
	}
	var err error
	s.cpus, err = allowedCPUs()
	if err != nil {
		return err
	}
	maxJobs := 0
	m.Skipped = make(map[int]string)
	for i, c := range m.Plan.Cases {
		if c.Jobs > len(s.cpus) {
			m.Skipped[i+1] = fmt.Sprintf("CPU 数不足（需要 %d，可用 %d）", c.Jobs, len(s.cpus))
			continue
		}
		maxJobs = max(maxJobs, c.Jobs)
	}
	if maxJobs == 0 {
		return nil
	}

	if err = os.MkdirAll(env.WorkDir, 0700); err != nil {
		return err
	}
	var fs syscall.Statfs_t
	if err = syscall.Statfs(env.WorkDir, &fs); err != nil {
		return err
	}
	requiredBytes := uint64(maxJobs) * jobFileSize
	if m.Plan.StorageMode == config.StorageLoop {
		requiredBytes += 96 << 20
	}
	if fs.Bavail*uint64(fs.Bsize) < requiredBytes {
		return fmt.Errorf("insufficient space in %s for %s workload (%d bytes required)", env.WorkDir, m.Plan.StorageMode, requiredBytes)
	}

	root := filepath.Join(env.WorkDir, ".huatuo-benchmark-"+m.ID)
	if err = os.Mkdir(root, 0700); err != nil {
		return err
	}
	s.fileDir = root
	m.Resources["private_root"] = root
	m.Resources["CPU 分配顺序"] = strings.Join(s.cpus[:maxJobs], ",")
	if err = result.Save(filepath.Join(s.Dir, "manifest.json"), m); err != nil {
		return err
	}

	pathOption := "--target"
	location := "宿主机工作盘"
	if m.Plan.StorageMode == config.StorageLoop {
		s.fileDir = filepath.Join(root, "mnt")
		if err := s.mountLoop(ctx, filepath.Join(root, "ext4.img")); err != nil {
			return err
		}

		pathOption = "--mountpoint"
		location = "4 GiB 私有 ext4 镜像"
	}
	m.Resources["测试文件"] = fmt.Sprintf("%s，每个 job 独立预写 64 MiB，共 %d 个文件。写负载两侧均在启动采集前重置文件。", location, maxJobs)

	resolve := func(column string) (string, error) {
		argv := []string{"findmnt", "-n", "-o", column, pathOption, s.fileDir}
		if err := s.Record(0, "", argv); err != nil {
			return "", err
		}
		out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
		return strings.TrimSpace(string(out)), err
	}
	s.device, err = resolve("MAJ:MIN")
	if err != nil {
		return fmt.Errorf("resolve workload filesystem device: %w", err)
	}
	if m.Plan.StorageMode == config.StorageLoop {
		loop, err := resolve("SOURCE")
		if err != nil {
			return fmt.Errorf("resolve loop backing device: %w", err)
		}
		args := []string{"losetup", "--direct-io=on", loop}
		if err = s.Record(0, "", args); err != nil {
			return err
		}
		if output, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("enable loop direct IO: %w: %s", err, output)
		}
		dio, err := os.ReadFile(filepath.Join("/sys/dev/block", s.device, "loop/dio"))
		if err != nil || strings.TrimSpace(string(dio)) != "1" {
			return fmt.Errorf("cannot confirm direct IO on %s (%s, %v)", loop, dio, err)
		}
		m.Resources["loop direct IO"] = "enabled"
	}

	m.Resources["device"] = s.device
	m.Software["测试文件系统"], err = resolve("SOURCE,FSTYPE,OPTIONS")
	if err != nil {
		return fmt.Errorf("inspect workload filesystem: %w", err)
	}
	if err = result.Save(filepath.Join(s.Dir, "manifest.json"), m); err != nil {
		return err
	}

	s.fileInodes = make([]uint64, maxJobs)
	return prepareFiles(ctx, s.fileDir, s.fileInodes)
}

func (s *Session) mountLoop(ctx context.Context, image string) error {
	f, err := os.OpenFile(image, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	err = f.Truncate(4 << 30)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Mkdir(s.fileDir, 0700); err != nil {
		return err
	}
	for _, args := range [][]string{{"mkfs.ext4", "-q", "-F", image}, {"mount", "-t", "ext4", "-o", "loop", image, s.fileDir}} {
		if err = s.Record(0, "", args); err != nil {
			return err
		}
		if out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w: %s", args[0], err, out)
		}
	}
	return nil
}

func (s *Session) Measure(ctx context.Context, sample *result.Sample, phase func(string) error) (err error) {
	plan := s.Manifest.Plan
	raw := filepath.Join(s.Dir, sample.Raw)
	if err = os.MkdirAll(raw, 0700); err != nil {
		return err
	}
	if err = huatuo.CheckConflict(); err != nil {
		return err
	}
	c := plan.Cases[sample.Case-1]
	plan.Args = append(slices.Clone(plan.Args), c.Options...)
	fileInodes := s.fileInodes[:c.Jobs]
	if strings.Contains(c.Mode, "write") || strings.Contains(c.Mode, "rw") || strings.Contains(c.Mode, "trim") {
		if err = phase("准备测试文件"); err != nil {
			return err
		}
		if err = prepareFiles(ctx, s.fileDir, fileInodes); err != nil {
			return err
		}
	}
	if sample.Group == "candidate" {
		seconds := int64((plan.Warmup+plan.Duration)/time.Second) + 120
		args := []string{s.tracer, "--bpf-path", s.object, "--device", s.device, "--duration", strconv.FormatInt(seconds, 10), "--output", "json", "--max-process", "4096", "--max-files-per-process", "4096"}
		if err = s.Record(sample.Round, sample.Group, args); err != nil {
			return err
		}
		if err = phase("等待 iotracing 就绪"); err != nil {
			return err
		}
		capture, startErr := huatuo.Start(ctx, args, raw)
		if startErr != nil {
			return startErr
		}
		defer func() {
			stopErr := capture.Stop()
			err = errors.Join(err, stopErr)
			if err == nil {
				var inode uint64
				inode, err = huatuo.Verify(raw, s.device, fileInodes)
				if err == nil {
					sample.Evidence = fmt.Sprintf("采集覆盖 fio 窗口，命中设备 %s 的测试文件 inode %d", s.device, inode)
				}
			}
		}()
	} else {
		sample.Evidence = "已核对无 Huatuo 测试进程"
	}
	output := filepath.Join(raw, "fio.json")
	args := workload.FioArgs(plan, s.fileDir, output, strings.Join(s.cpus[:c.Jobs], ","), sample.Round)
	if err = s.Record(sample.Round, sample.Group, append([]string{s.fio}, args...)); err != nil {
		return err
	}
	if err = phase("fio 预热"); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(raw, "fio.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	timeout, cancel := context.WithTimeout(ctx, plan.Warmup+plan.Duration+90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(timeout, s.fio, args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err = cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t := time.NewTimer(plan.Warmup)
	defer t.Stop()
	select {
	case err = <-done:
	case <-t.C:
		if stageErr := phase("fio 正式采样"); stageErr != nil {
			cancel()
			return errors.Join(stageErr, <-done)
		}
		err = <-done
	}
	if err != nil {
		return fmt.Errorf("fio: %w (see %s/fio.log)", err, sample.Raw)
	}
	sample.Metrics, err = workload.ParseFio(output, plan.Duration)
	return err
}
