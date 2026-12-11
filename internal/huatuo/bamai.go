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
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Bamai struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func StartBamai(ctx context.Context, argv []string, raw, url string) (*Bamai, error) {
	log, err := os.Create(filepath.Join(raw, "bamai.log"))
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Dir = raw
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	b := &Bamai{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() { b.err = cmd.Wait(); close(b.done) }()
	ready, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	client := &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	for {
		select {
		case <-b.done:
			return nil, fmt.Errorf("bamai exited before readiness (%v), see %s/bamai.log", b.err, raw)
		case <-ready.Done():
			return nil, errors.Join(fmt.Errorf("bamai readiness: %w", ready.Err()), b.Stop())
		case <-tick.C:
			req, err := http.NewRequestWithContext(ready, http.MethodGet, url+"/readyz", nil)
			if err != nil {
				return nil, errors.Join(err, b.Stop())
			}
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return b, nil
			}
		}
	}
}

func (b *Bamai) Stop() error {
	select {
	case <-b.done:
		return fmt.Errorf("bamai exited during measurement (%v)", b.err)
	default:
	}
	if err := b.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	select {
	case <-b.done:
		return b.err
	case <-time.After(75 * time.Second):
		err := b.cmd.Process.Kill()
		<-b.done
		return errors.Join(errors.New("bamai shutdown timed out"), err, b.err)
	}
}

// ProcSample reads process CPU ticks and resident pages without triggering a scrape.
func (b *Bamai) ProcSample() (uint64, uint64, error) {
	p := filepath.Join("/proc", strconv.Itoa(b.cmd.Process.Pid), "stat")
	data, err := os.ReadFile(p)
	if err != nil {
		return 0, 0, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return 0, 0, fmt.Errorf("invalid %s", p)
	}
	f := strings.Fields(string(data[end+1:]))
	if len(f) < 22 || f[0] == "Z" {
		return 0, 0, fmt.Errorf("invalid or exited bamai in %s", p)
	}
	user, e1 := strconv.ParseUint(f[11], 10, 64)
	system, e2 := strconv.ParseUint(f[12], 10, 64)
	rss, e3 := strconv.ParseUint(f[21], 10, 64)
	return user + system, rss * uint64(os.Getpagesize()), errors.Join(e1, e2, e3)
}

func Scrape(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/metrics", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("metrics endpoint returned %s", resp.Status)
	}
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil && n == 0 {
		return errors.New("empty metrics response")
	}
	return err
}
