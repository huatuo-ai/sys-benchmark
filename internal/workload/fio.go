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

package workload

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func ValidateFio(plan config.Plan) error {
	if plan.Duration%time.Second != 0 || plan.Warmup%time.Second != 0 {
		return fmt.Errorf("fio measurement windows require whole seconds")
	}
	managed := map[string]string{
		"runtime":             plan.Duration.String(),
		"ramp_time":           plan.Warmup.String(),
		"time_based":          "measurement window",
		"output":              "raw/fio.json",
		"output-format":       "json",
		"filename":            "private test file",
		"directory":           "private filesystem",
		"filename_format":     "private test file",
		"name":                "single benchmark job",
		"group_reporting":     "paired statistics",
		"randseed":            "round number",
		"randrepeat":          "same seed for both sides",
		"cpus_allowed_policy": "one CPU per job",
		"nrfiles":             "one file per job",
		"cpus_allowed":        "assigned CPU",
		"allow_file_create":   "prewritten test file",
		"section":             "single benchmark job",
		"client":              "local workload",
		"server":              "local workload",
		"remote-config":       "single benchmark job",
		"showcmd":             "measurement",
	}
	mayHaveValue := false
	for _, arg := range plan.Args {
		if !strings.HasPrefix(arg, "--") {
			if !mayHaveValue || arg == "" || strings.HasPrefix(arg, "-") {
				return fmt.Errorf("unexpected fio argument %q; use native long options", arg)
			}
			mayHaveValue = false
			continue
		}
		name, _, hasValue := strings.Cut(arg[2:], "=")
		if name == "" {
			return fmt.Errorf("empty fio option")
		}
		if value, reserved := managed[name]; reserved {
			return fmt.Errorf("fio argument %q conflicts with managed --%s (%s)", arg, name, value)
		}
		mayHaveValue = !hasValue
	}
	return nil
}

func FioArgs(plan config.Plan, dir, output, cpu string, round int) []string {
	args := []string{"--name=huatuo-benchmark"}
	args = append(args, plan.Args...)
	return append(args, "--directory="+dir, "--filename_format=job.$jobnum", "--cpus_allowed_policy=split", "--allow_file_create=0", "--cpus_allowed="+cpu, "--group_reporting",
		"--randrepeat=1", "--randseed="+strconv.Itoa(round), "--time_based",
		fmt.Sprintf("--ramp_time=%ds", int64(plan.Warmup/time.Second)), fmt.Sprintf("--runtime=%ds", int64(plan.Duration/time.Second)),
		"--output-format=json", "--output="+output)
}

type direction struct {
	Bytes          uint64   `json:"io_bytes"`
	BytesPerSecond *float64 `json:"bw_bytes"`
	IOPS           *float64 `json:"iops"`
	RuntimeMS      int64    `json:"runtime"`
	Clat           struct {
		Percentiles map[string]float64 `json:"percentile"`
	} `json:"clat_ns"`
}

func ParseFio(path string, expected time.Duration) (map[string]float64, error) {
	var output struct {
		Jobs []struct {
			Error *int      `json:"error"`
			Read  direction `json:"read"`
			Write direction `json:"write"`
			Trim  direction `json:"trim"`
		} `json:"jobs"`
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &output); err != nil {
		return nil, fmt.Errorf("decode fio JSON: %w", err)
	}
	if len(output.Jobs) != 1 {
		return nil, fmt.Errorf("expected one fio reporting group, got %d", len(output.Jobs))
	}
	job := output.Jobs[0]
	if job.Error == nil || *job.Error != 0 {
		return nil, fmt.Errorf("fio result has missing or unsuccessful job status")
	}
	metrics := map[string]float64{}
	var longest int64
	for name, d := range map[string]direction{
		"read":  job.Read,
		"write": job.Write,
		"trim":  job.Trim,
	} {
		if d.Bytes == 0 {
			continue
		}
		if d.BytesPerSecond == nil || d.IOPS == nil || *d.BytesPerSecond <= 0 || *d.IOPS <= 0 {
			return nil, fmt.Errorf("incomplete fio %s rates", name)
		}
		metrics[name+" MiB/s"] = *d.BytesPerSecond / (1024 * 1024)
		metrics[name+" IOPS"] = *d.IOPS
		longest = max(longest, d.RuntimeMS)
		for q, v := range d.Clat.Percentiles {
			p, err := strconv.ParseFloat(q, 64)
			if err == nil && p == 99 && v >= 0 && !math.IsInf(v, 0) {
				metrics[name+" clat P99 ms"] = v / 1e6
			}
		}
	}
	if len(metrics) == 0 || longest < expected.Milliseconds()-1 {
		return nil, fmt.Errorf("fio measured %d ms with %d metrics, expected %s", longest, len(metrics), expected)
	}
	return metrics, nil
}
