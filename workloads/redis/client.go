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

package redis

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/command"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/container"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

type Phase int

const (
	PhaseUnknown Phase = iota
	Warmup
	MeasurementPhase
)

func Run(ctx context.Context, archive *result.Recorder, engine *container.Engine, program config.Program, variables map[string]string, round int, group, raw string, phase Phase) (result.Measurement, error) {
	var measured result.Measurement
	if phase != Warmup && phase != MeasurementPhase {
		return measured, fmt.Errorf("invalid Redis measurement phase")
	}
	if err := os.MkdirAll(raw, 0700); err != nil {
		return measured, err
	}
	values := make(map[string]string, len(variables)+1)
	for k, v := range variables {
		values[k] = v
	}
	values["raw_dir"] = raw
	var args []string
	for _, arg := range program.Args {
		value, err := config.Render(arg, values)
		if err != nil {
			return measured, err
		}
		args = append(args, value)
	}
	seconds, err := strconv.Atoi(values["phase_seconds"])
	if err != nil || seconds <= 0 {
		return measured, fmt.Errorf("positive phase_seconds is required")
	}
	value, ok := config.Option(args, "--test-time")
	if !ok || value != strconv.Itoa(seconds) {
		return measured, fmt.Errorf("memtier --test-time must match phase_seconds (%d)", seconds)
	}
	output, ok := config.Option(args, "--json-out-file")
	if !ok {
		return measured, fmt.Errorf("memtier JSON output is required")
	}
	if program.Tool == "docker" {
		if !strings.HasPrefix(output, "/results/") || filepath.Base(output) != strings.TrimPrefix(output, "/results/") {
			return measured, fmt.Errorf("container memtier output must be a file in /results")
		}
		output = filepath.Join(raw, filepath.Base(output))
	} else if filepath.Dir(output) != raw {
		return measured, fmt.Errorf("memtier output must be in its raw directory")
	}
	bounded, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second+90*time.Second)
	defer cancel()
	if program.Tool == "docker" {
		if engine == nil {
			return measured, fmt.Errorf("Docker engine is required")
		}
		instance, err := engine.Create(bounded, program, values, raw)
		if err != nil {
			return measured, err
		}
		if err = instance.Start(bounded); err == nil {
			err = instance.Wait(bounded)
		}
		cleanup, release := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer release()
		err = errors.Join(err, instance.Stop(cleanup))
		if err != nil {
			return measured, err
		}
	} else {
		process, err := command.Start(bounded, archive, program, values, round, group, raw)
		if err != nil {
			return measured, err
		}
		if err = process.Wait(bounded); err != nil {
			return measured, err
		}
	}
	return ParseMemtier(output, time.Duration(seconds)*time.Second)
}
