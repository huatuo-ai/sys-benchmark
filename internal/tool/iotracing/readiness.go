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

package iotracing

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/execution"
)

func WaitReady(ctx context.Context, process *execution.Process) error {
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := process.Alive(); err != nil {
			return err
		}
		data, err := os.ReadFile(process.Stderr)
		if err != nil {
			return err
		}
		if strings.Contains("\n"+string(data), "\niotracing: capture ready\n") {
			return nil
		}
		select {
		case <-ready.Done():
			return fmt.Errorf("iotracing readiness: %w", ready.Err())
		case <-tick.C:
		}
	}
}
