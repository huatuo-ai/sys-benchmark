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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
	"gopkg.in/yaml.v3"
)

// This host-wide lock is independent of both the caller's cwd and results_dir.
const lockPath = "/tmp/huatuo-benchmark.lock"

type BenchmarkRun struct {
	Plan   config.Plan
	Charts config.ChartConfigSnapshot
}

func Start(ctx context.Context, runs []BenchmarkRun) ([]string, error) {
	if len(runs) == 0 {
		return nil, errors.New("no benchmarks configured")
	}
	lock, err := acquireHost(ctx, runs[0].Plan.Environment.ResultsDir)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	var dirs []string
	for _, run := range runs {
		dir, err := createRun(run.Plan, run.Charts)
		if err != nil {
			for _, created := range dirs {
				err = errors.Join(err, os.RemoveAll(created))
			}
			return nil, fmt.Errorf("prepare benchmark %q: %w", run.Plan.Name, err)
		}
		dirs = append(dirs, dir)
	}
	return dirs, launchWorker(lock, dirs, nil, false)
}

func createRun(plan config.Plan, snapshot config.ChartConfigSnapshot) (_ string, err error) {
	var nonce [6]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return "", err
	}
	id := time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(nonce[:])
	dir := filepath.Join(plan.Environment.ResultsDir, id)
	if err = os.MkdirAll(plan.Environment.ResultsDir, 0700); err != nil {
		return "", err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	if err = os.Mkdir(filepath.Join(dir, "raw"), 0700); err != nil {
		return "", err
	}
	err = validatePlan(plan)
	if err != nil {
		return "", err
	}
	description := tool.Describe(plan)
	if err := description.Validate(); err != nil {
		return "", err
	}
	baseline, candidate := "运行相同业务与压测程序，不启动 factor", "所有配置的 factor 就绪后运行相同负载"
	switch plan.Method {
	case config.MethodFio:
		baseline = "只运行 fio，使用轮号作为随机种子"
		candidate = "独立 iotracing 就绪后运行相同 fio 负载，包含相同 ramp_time"
	case config.MethodScrape:
		baseline = "运行相同 bamai 与 Redis 负载，无主动抓取"
		candidate = "在正式窗口按配置间隔抓取 bamai /metrics"
	}

	m := measurement.Manifest{
		Description: &description,
		Schema:      measurement.SchemaVersion,
		ID:          id,
		Directory:   dir,
		Plan:        plan,
		Started:     time.Now(),
		Baseline:    baseline,
		Candidate:   candidate,
	}
	if err = measurement.Save(filepath.Join(dir, "manifest.json"), m); err != nil {
		return "", err
	}
	b, err := plan.MarshalConfig()
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "bench.yaml"), b, 0600); err != nil {
		return "", err
	}

	if len(plan.Images) > 0 {
		images := strings.Join(plan.Images, "\n") + "\n"
		if err = os.WriteFile(filepath.Join(dir, "images.lock"), []byte(images), 0600); err != nil {
			return "", err
		}
	}
	chartConfig, err := yaml.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "charts.yaml"), chartConfig, 0600); err != nil {
		return "", err
	}

	return dir, nil
}

func acquireHost(ctx context.Context, resultsDir string) (*os.File, error) {
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			lock.Close()
		}
	}()
	fi, err := lock.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("unexpected owner or permissions on %s", lockPath)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		owner, _ := io.ReadAll(io.LimitReader(lock, 4096))
		return nil, fmt.Errorf("host is busy (%s): %w", strings.TrimSpace(string(owner)), err)
	}
	previous, err := io.ReadAll(io.LimitReader(lock, 4096))
	if err != nil {
		return nil, err
	}
	if err = recoverRun(ctx, string(previous)); err != nil {
		return nil, err
	}
	if len(previous) == 0 {
		// /tmp can be cleared on reboot. Recover original archives only;
		// copies made for offline reporting do not own these resources.
		dirs, err := filepath.Glob(filepath.Join(resultsDir, "*", "status.json"))
		if err != nil {
			return nil, err
		}
		for _, statusPath := range dirs {
			dir := filepath.Dir(statusPath)
			st, err := ReadStatus(dir)
			if err != nil {
				return nil, err
			}
			if st.State != "interrupted" || st.Cleanup == cleanupRecovered {
				continue
			}
			var m measurement.Manifest
			if err = readManifest(dir, &m); err != nil {
				return nil, err
			}
			if m.Plan.Environment.ResultsDir != resultsDir || m.Plan.Environment.WorkDir != filepath.Dir(resultsDir) {
				continue
			}
			if err = recoverRun(ctx, dir); err != nil {
				return nil, err
			}
		}
	}
	keep = true
	return lock, nil
}

func launchWorker(lock *os.File, dirs, resume []string, wait bool) error {
	dir := dirs[0]
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	log, err := os.OpenFile(filepath.Join(dir, "worker.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := append([]string{"_worker", dir}, resume...)
	if len(dirs) > 1 {
		args = append([]string{"_batch"}, dirs...)
	}
	child := exec.Command(exe, args...)
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Stdout, child.Stderr = log, log
	child.ExtraFiles = []*os.File{lock, writer}
	if err = child.Start(); err != nil {
		return err
	}
	writer.Close()
	var ack [1]byte
	if err = reader.SetReadDeadline(time.Now().Add(15 * time.Second)); err == nil {
		_, err = io.ReadFull(reader, ack[:])
	}
	if err != nil || ack[0] != 1 {
		stopErr := child.Process.Kill()
		waitErr := child.Wait()
		return errors.Join(fmt.Errorf("worker handshake failed (see %s/worker.log)", dir), err, stopErr, waitErr)
	}
	if wait {
		return child.Wait()
	}
	return child.Process.Release()
}

func Worker(ctx context.Context, dirs, resume []string) (workerErr error) {
	lock := os.NewFile(3, "lock")
	ready := os.NewFile(4, "ready")
	if lock == nil || ready == nil {
		return errors.New("worker requires inherited file descriptors")
	}
	defer lock.Close()
	defer ready.Close()
	syscall.CloseOnExec(int(lock.Fd()))
	syscall.CloseOnExec(int(ready.Fd()))
	fi, err := lock.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(lockPath)
	if err != nil || !os.SameFile(current, fi) {
		return errors.New("invalid worker lock")
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("worker does not hold host lock: %w", err)
	}
	boot, ticks, err := identity(os.Getpid())
	if err != nil {
		return err
	}
	owner := Status{PID: os.Getpid(), BootID: boot, StartTicks: ticks}
	var queue []workerRun
	defer func() {
		for _, run := range queue {
			if run.status.State == "queued" {
				run.status.cancelQueued()
				workerErr = errors.Join(workerErr, measurement.Save(filepath.Join(run.dir, "status.json"), &run.status))
			}
		}
	}()
	for _, dir := range dirs {
		run := workerRun{dir: dir, status: owner}
		if err := readManifest(dir, &run.manifest); err != nil {
			return err
		}
		m := &run.manifest
		if filepath.Join(m.Plan.Environment.ResultsDir, m.ID) != dir || strings.ContainsRune(dir, '\n') {
			return fmt.Errorf("invalid worker directory %q", dir)
		}
		s := &run.status
		s.ID, s.Scenario = m.ID, m.Plan.Name
		s.Rounds, s.Cases = m.Plan.Rounds, len(m.Plan.Combinations)
		if len(queue) > 0 {
			s.State, s.Phase = "queued", "waiting for previous benchmark"
			if err := measurement.Save(filepath.Join(dir, "status.json"), s); err != nil {
				return err
			}
		}
		queue = append(queue, run)
	}
	for i := range queue {
		run := &queue[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 {
			if err := redirectWorkerLog(run.dir); err != nil {
				return err
			}
			run.manifest.Started = time.Now()
			if err := measurement.Save(filepath.Join(run.dir, "manifest.json"), &run.manifest); err != nil {
				return err
			}
		}
		if err := run.start(lock); err != nil {
			return err
		}
		if i == 0 {
			if _, err := ready.Write([]byte{1}); err != nil {
				return err
			}
			ready.Close()
		}
		err := execute(ctx, run.dir, &run.manifest, &run.status, resume)
		if run.status.Cleanup == cleanupDone {
			err = errors.Join(err, lock.Truncate(0))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type workerRun struct {
	dir      string
	manifest measurement.Manifest
	status   Status
}

func (r *workerRun) start(lock *os.File) error {
	r.status.State, r.status.Phase = "running", "starting"
	r.status.Started, r.status.Updated = r.manifest.Started, time.Now()
	if err := measurement.Save(filepath.Join(r.dir, "status.json"), &r.status); err != nil {
		return err
	}
	if err := lock.Truncate(0); err != nil {
		return err
	}
	_, err := lock.WriteAt([]byte(r.dir), 0)
	return err
}

func redirectWorkerLog(dir string) error {
	log, err := os.OpenFile(filepath.Join(dir, "worker.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	return errors.Join(syscall.Dup3(int(log.Fd()), 1, 0), syscall.Dup3(int(log.Fd()), 2, 0))
}
