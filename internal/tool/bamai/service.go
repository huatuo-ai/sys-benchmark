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

package bamai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
)

type Service struct{ Process *execution.Process }

func Start(ctx context.Context, executor *execution.Executor, program config.Program, variables map[string]string, raw, url string) (*Service, error) {
	process, err := executor.Start(ctx, program, variables, raw)
	if err != nil {
		return nil, err
	}
	b := &Service{Process: process}
	ready, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	client := &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	for {
		if err := process.Alive(); err != nil {
			return nil, errors.Join(err, b.Stop())
		}
		select {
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

// Stop allows bamai to finish flushing collectors before execution escalates.
func (b *Service) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	return b.Process.Stop(ctx, syscall.SIGTERM)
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
