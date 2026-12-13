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
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"gopkg.in/yaml.v3"
)

// This host-wide lock is independent of both the caller's cwd and results_dir.
const lockPath = "/tmp/huatuo-benchmark.lock"

func Start(ctx context.Context, plan config.Plan, scenarios map[string]Scenario, snapshot config.ChartConfigSnapshot) (string, error) {
	lock, err := acquireHost(ctx, plan.Environment.ResultsDir, scenarios)
	if err != nil {
		return "", err
	}
	defer lock.Close()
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
	if err = os.Mkdir(filepath.Join(dir, "raw"), 0700); err != nil {
		return "", err
	}
	m := result.Manifest{
		Schema:    result.SchemaVersion,
		ID:        id,
		Directory: dir,
		Plan:      plan,
		Started:   time.Now(),
		Baseline:  scenarios[plan.Name].Baseline,
		Candidate: scenarios[plan.Name].Candidate,
	}
	if err = result.Save(filepath.Join(dir, "manifest.json"), m); err != nil {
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

	return dir, launchWorker(lock, dir, nil, false)
}

func acquireHost(ctx context.Context, resultsDir string, scenarios map[string]Scenario) (*os.File, error) {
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
	if err = recoverRun(ctx, string(previous), scenarios); err != nil {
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
			if st.State != "interrupted" || st.Cleanup == "已恢复清理" {
				continue
			}
			var m result.Manifest
			if err = result.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
				return nil, err
			}
			if m.Plan.Environment.ResultsDir != resultsDir || m.Plan.Environment.WorkDir != filepath.Dir(resultsDir) {
				continue
			}
			if err = recoverRun(ctx, dir, scenarios); err != nil {
				return nil, err
			}
		}
	}
	keep = true
	return lock, nil
}

func launchWorker(lock *os.File, dir string, args []string, wait bool) error {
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
	child := exec.Command(exe, append([]string{"_worker", dir}, args...)...)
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

func Worker(ctx context.Context, dir string, scenarios map[string]Scenario, resume []string) error {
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
	var m result.Manifest
	if err = result.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return err
	}
	if filepath.Join(m.Plan.Environment.ResultsDir, m.ID) != dir || strings.ContainsRune(dir, '\n') {
		return errors.New("invalid worker directory")
	}
	boot, ticks, err := identity(os.Getpid())
	if err != nil {
		return err
	}
	s := Status{
		ID:         m.ID,
		Scenario:   m.Plan.Name,
		State:      "running",
		Phase:      "启动",
		Rounds:     m.Plan.Rounds,
		Cases:      len(m.Plan.Combinations),
		Started:    m.Started,
		Updated:    time.Now(),
		PID:        os.Getpid(),
		BootID:     boot,
		StartTicks: ticks,
	}
	if err = result.Save(filepath.Join(dir, "status.json"), &s); err != nil {
		return err
	}
	if err = lock.Truncate(0); err != nil {
		return err
	}
	if _, err = lock.WriteAt([]byte(dir), 0); err != nil {
		return err
	}
	if _, err = ready.Write([]byte{1}); err != nil {
		return err
	}
	ready.Close()
	scenario, ok := scenarios[m.Plan.Name]
	if !ok {
		return fmt.Errorf("unknown worker scenario %q", m.Plan.Name)
	}
	err = execute(ctx, dir, &m, &s, scenario, resume)
	if s.Cleanup == "已清理" {
		err = errors.Join(err, lock.Truncate(0))
	}
	return err
}
