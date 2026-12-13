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

package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

type Process struct {
	Argv          []string
	Identity      host.Process
	Started       time.Time
	Finished      time.Time
	Stdout        string
	Stderr        string
	cmd           *exec.Cmd
	done          chan struct{}
	err           error
	rec           *measurement.Archive
	commandIndex  int
	resourceIndex int
	saved         bool
	stopSignal    syscall.Signal
}

func (e *Executor) Start(ctx context.Context, program config.Program, variables map[string]string, raw string) (*Process, error) {
	rec, round, group := e.Archive, e.Round, e.Group
	if program.Load == config.LoadFactor && group == "baseline" {
		return nil, fmt.Errorf("factor %s cannot execute in baseline", program.Name)
	}
	argv, err := NativeCommand(program, variables, raw)
	if err != nil {
		return nil, err
	}

	if err = os.MkdirAll(raw, 0700); err != nil {
		return nil, err
	}
	stdout := filepath.Join(raw, program.Name+".stdout")
	stderr := filepath.Join(raw, program.Name+".stderr")
	out, err := os.OpenFile(stdout, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	log, err := os.OpenFile(stderr, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	index := len(rec.Manifest.Commands)
	rec.Manifest.Commands = append(rec.Manifest.Commands, measurement.Command{
		Attempt:   rec.Attempt,
		Case:      rec.Case,
		Round:     round,
		Group:     group,
		Argv:      argv,
		Program:   program.Name,
		Directory: raw,
		Load:      program.Load,
		Stdout:    stdout,
		Stderr:    stderr,
	})
	if err = measurement.Save(filepath.Join(rec.Dir, "manifest.json"), rec.Manifest); err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = out
	cmd.Stderr = log
	cmd.Dir = raw
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", program.Name, err)
	}
	started := time.Now()
	rec.Manifest.Commands[index].Started = started
	p := &Process{
		Argv:          argv,
		Started:       started,
		Stdout:        stdout,
		Stderr:        stderr,
		cmd:           cmd,
		done:          make(chan struct{}),
		rec:           rec,
		commandIndex:  index,
		resourceIndex: -1,
	}
	p.Identity, err = host.ReadProcess(cmd.Process.Pid)
	if err != nil {
		killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		waitErr := cmd.Wait()
		return nil, errors.Join(fmt.Errorf("establish %s process identity: %w", program.Name, err), killErr, waitErr)
	}
	p.resourceIndex = len(rec.Manifest.Owned)
	rec.Manifest.Owned = append(rec.Manifest.Owned, measurement.Resource{
		Kind:       "process",
		Name:       program.Name,
		Program:    program.Name,
		PID:        p.Identity.PID,
		BootID:     p.Identity.BootID,
		StartTicks: p.Identity.StartTicks,
		State:      "running",
	})
	go func() { p.err = cmd.Wait(); p.Finished = time.Now(); close(p.done) }()
	if err = measurement.Save(filepath.Join(rec.Dir, "manifest.json"), rec.Manifest); err != nil {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return nil, errors.Join(err, p.Stop(stop, syscall.SIGTERM))
	}
	return p, nil
}

// NativeCommand preserves argv boundaries while rendering variables and CPU affinity.
func NativeCommand(program config.Program, variables map[string]string, raw string) ([]string, error) {

	cpu, err := host.CPUSet(program.CPUs)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(variables)+2)
	for k, v := range variables {
		values[k] = v
	}
	values["program_cpus"] = cpu
	values["raw_dir"] = raw
	tool, err := config.Render(program.Tool, values)
	if err != nil {
		return nil, err
	}
	var args []string
	for _, arg := range program.Args {
		value, e := config.Render(arg, values)
		if e != nil {
			return nil, e
		}
		args = append(args, value)
	}
	argv := append([]string{tool}, args...)
	if program.CPUs != "" {
		argv = append([]string{"taskset", "-c", cpu}, argv...)
	}
	return argv, nil
}

func (p *Process) Alive() error {
	select {
	case <-p.done:
		return fmt.Errorf("program exited (%v); see %s", p.err, p.Stderr)
	default:
		return nil
	}
}

func (p *Process) save() error {
	if p.saved {
		return nil
	}
	p.saved = true
	entry := &p.rec.Manifest.Commands[p.commandIndex]
	entry.Finished = p.Finished
	code := p.cmd.ProcessState.ExitCode()
	entry.ExitCode = &code
	if p.resourceIndex >= 0 {
		p.rec.Manifest.Owned[p.resourceIndex].State = "released"
	}
	return measurement.Save(filepath.Join(p.rec.Dir, "manifest.json"), p.rec.Manifest)
}

func (p *Process) Wait(ctx context.Context) error {
	select {
	case <-p.done:
		return errors.Join(p.err, p.save())
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(ctx.Err(), p.Stop(stop, syscall.SIGTERM))
	}
}

func (p *Process) Stop(ctx context.Context, signal syscall.Signal) error {
	select {
	case <-p.done:
		return errors.Join(p.shutdownError(), p.save())
	default:
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	p.stopSignal = signal
	select {
	case <-p.done:
		return errors.Join(p.shutdownError(), p.save())
	case <-ctx.Done():
		killErr := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-p.done
		return errors.Join(fmt.Errorf("program shutdown timed out: %w", ctx.Err()), killErr, p.save())
	}
}

func (p *Process) shutdownError() error {
	var exit *exec.ExitError
	if p.stopSignal != 0 && errors.As(p.err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() && status.Signal() == p.stopSignal {
			return nil
		}
	}
	return p.err
}

// Cleanup validates the original owner and PID identity before terminating children.
func Cleanup(ctx context.Context, rec *measurement.Archive) error {
	if rec.Manifest.Directory != "" && rec.Manifest.Directory != rec.Dir {
		return fmt.Errorf("copied archive does not own runtime resources")
	}
	var failures []error
	for i := len(rec.Manifest.Owned) - 1; i >= 0; i-- {
		resource := &rec.Manifest.Owned[i]
		if resource.Kind != "process" || resource.State == "released" {
			continue
		}
		identity, err := host.ReadProcess(resource.PID)
		if os.IsNotExist(err) || errors.Is(err, os.ErrProcessDone) {
			resource.State = "released"
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if identity.BootID != resource.BootID || identity.StartTicks != resource.StartTicks {
			failures = append(failures, fmt.Errorf("process %d changed identity", resource.PID))
			continue
		}
		if err = syscall.Kill(-resource.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			failures = append(failures, err)
			continue
		}
		timer := time.NewTimer(5 * time.Second)
		tick := time.NewTicker(50 * time.Millisecond)
	wait:
		for {
			select {
			case <-ctx.Done():
				failures = append(failures, ctx.Err())
				break wait
			case <-timer.C:
				if err = syscall.Kill(-resource.PID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
					failures = append(failures, err)
				}
				resource.State = "released"
				break wait
			case <-tick.C:
				if _, err = host.ReadProcess(resource.PID); os.IsNotExist(err) || errors.Is(err, os.ErrProcessDone) {
					resource.State = "released"
					break wait
				}
			}
		}
		timer.Stop()
		tick.Stop()
	}
	return errors.Join(append(failures, measurement.Save(filepath.Join(rec.Dir, "manifest.json"), rec.Manifest))...)
}
