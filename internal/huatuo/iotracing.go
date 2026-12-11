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

package huatuo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Capture owns the child until Stop has waited for its final JSON output.
type Capture struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func Start(ctx context.Context, argv []string, raw string) (*Capture, error) {
	out, err := os.OpenFile(filepath.Join(raw, "iotracing.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	logPath := filepath.Join(raw, "iotracing.stderr")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = out, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	c := &Capture{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() { c.err = cmd.Wait(); close(c.done) }()
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return nil, fmt.Errorf("iotracing exited before readiness (%v), see %s", c.err, logPath)
		case <-ready.Done():
			return nil, errors.Join(fmt.Errorf("waiting for iotracing readiness: %w", ready.Err()), c.Stop())
		case <-tick.C:
			b, err := os.ReadFile(logPath)
			if err != nil {
				return nil, errors.Join(err, c.Stop())
			}
			if strings.Contains("\n"+string(b), "\niotracing: capture ready\n") {
				return c, nil
			}
		}
	}
}

func (c *Capture) Stop() error {
	select {
	case <-c.done:
		return fmt.Errorf("iotracing exited before measurement end (%v)", c.err)
	default:
	}
	err := c.cmd.Process.Signal(syscall.SIGTERM)
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-c.done:
		return c.err
	case <-time.After(15 * time.Second):
		killErr := c.cmd.Process.Kill()
		<-c.done
		return errors.Join(fmt.Errorf("iotracing shutdown timed out"), killErr, c.err)
	}
}

func Verify(raw, device string, fileInodes []uint64) (uint64, error) {
	var snapshot struct {
		Failure   string `json:"failure_reason"`
		Processes []struct {
			Files []struct {
				Inode uint64 `json:"inode"`
				Major uint32 `json:"major"`
				Minor uint32 `json:"minor"`
				Read  uint64 `json:"fs_read_bps"`
				Write uint64 `json:"fs_write_bps"`
			} `json:"total_files"`
		} `json:"process_file_io_stats"`
	}
	b, err := os.ReadFile(filepath.Join(raw, "iotracing.json"))
	if err != nil {
		return 0, err
	}
	if err = json.Unmarshal(b, &snapshot); err != nil {
		return 0, fmt.Errorf("decode iotracing snapshot: %w", err)
	}
	if snapshot.Failure != "" {
		return 0, fmt.Errorf("iotracing reported %s", snapshot.Failure)
	}
	for _, p := range snapshot.Processes {
		for _, f := range p.Files {
			if (f.Read > 0 || f.Write > 0) && f.Inode != 0 && slices.Contains(fileInodes, f.Inode) &&
				fmt.Sprintf("%d:%d", f.Major, f.Minor) == device {
				return f.Inode, nil
			}
		}
	}
	return 0, fmt.Errorf("no measured fio workload file on device %s (expected inodes %v)", device, fileInodes)
}
