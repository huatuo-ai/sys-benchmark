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

package fio

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func TestFioArgs(t *testing.T) {
	plan := config.Plan{
		Duration: 15 * time.Second,
		Warmup:   2 * time.Second,
		Args:     []string{"--direct=1", "--rw=randread", "--norandommap", "--iodepth=256", "--bs", "4k"},
	}
	if err := ValidateLegacy(plan); err != nil {
		t.Fatal(err)
	}
	args := config.FioArgs(plan, "/mnt/private file", "/tmp/out", "4", 3)
	if !slices.Equal(args[1:1+len(plan.Args)], plan.Args) {
		t.Fatalf("raw arguments changed: %q", args)
	}
	for _, want := range []string{"--runtime=15s", "--ramp_time=2s", "--randseed=3", "--directory=/mnt/private file", "--filename_format=job.$jobnum", "--cpus_allowed_policy=split"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, arg := range []string{"--runtime=60", "--output=/other", "--filename", "job.fio"} {
		t.Run(arg, func(t *testing.T) {
			plan.Args = []string{arg}
			if err := ValidateLegacy(plan); err == nil {
				t.Fatal("accepted conflicting option")
			}
		})
	}
}

func TestParse(t *testing.T) {
	path := filepath.Join("..", "..", "..", "integration", "testdata", "test_fio.json")
	metrics, err := Parse(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]float64{
		"read MiB/s":       78941090.0 / 1048576,
		"read IOPS":        19272.727273,
		"read clat P99 ms": 0.049920,
	} {
		if metrics[k] != want {
			t.Errorf("%s = %v, want %v", k, metrics[k], want)
		}
	}
	if _, err = Parse(path, time.Minute); err == nil {
		t.Fatal("accepted partial window")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "incomplete.json")
	if err = os.WriteFile(missing, []byte(strings.Replace(string(data), "\"bw_bytes\"", "\"missing\"", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Parse(missing, time.Second); err == nil {
		t.Fatal("accepted missing rate")
	}
}
