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

package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/benchmarks/metrics"
	"github.com/huatuo-ai/sys-benchmark/internal/benchmarks/storage"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func TestResolve(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bench.yaml")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("environment: {work_dir: work, huatuo_dir: build, results_dir: runs}\ndefaults: {rounds: 5, duration: 2s}\nscenarios:\n  - {name: iotracing, warmup: 0s, duration: 3s, args: [--rw=read]}\n")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := cfg.Resolve(storage.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if p.StorageMode != config.StorageHostFile || p.Rounds != 5 || p.Warmup != 0 || p.Duration != 3*time.Second || len(p.Args) != 1 || p.Environment.ResultsDir != filepath.Join(filepath.Dir(path), "work", "runs") {
		t.Fatalf("bad precedence or relative paths: %+v", p)
	}
	write("environment: {results_dir: runs}\ndefaults: {ronds: 4}\n")
	if _, err = config.Load(path); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestStorageMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bench.yaml")
	for _, tc := range []struct {
		plan  config.Plan
		mode  string
		valid bool
	}{
		{
			plan:  storage.Defaults(),
			mode:  "loop",
			valid: true,
		},
		{
			plan:  storage.Defaults(),
			mode:  "host_file",
			valid: true,
		},
		{
			plan: storage.Defaults(),
			mode: "raw",
		},
		{
			plan: metrics.Defaults(),
			mode: "loop",
		},
	} {
		t.Run(tc.plan.Name+"/"+tc.mode, func(t *testing.T) {
			body := "environment: {work_dir: work, huatuo_dir: build, results_dir: runs}\nscenarios: [{name: " + tc.plan.Name + ", storage_mode: " + tc.mode + "}]\n"
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := cfg.Resolve(tc.plan)
			if (err == nil) != tc.valid || tc.valid && string(got.StorageMode) != tc.mode {
				t.Fatalf("mode %q: got %q, err %v", tc.mode, got.StorageMode, err)
			}
		})
	}
}

func TestPlanConfigRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name     string
		defaults config.Plan
		settings string
	}{
		{
			name:     "built-in sweep",
			defaults: storage.Defaults(),
		},
		{
			name:     "empty fio arguments",
			defaults: storage.Defaults(),
			settings: "args: []",
		},
		{
			name:     "explicit matrix",
			defaults: storage.Defaults(),
			settings: "matrix: {--bs: [4k, 64k]}",
		},
		{
			name:     "loop device",
			defaults: storage.Defaults(),
			settings: "storage_mode: loop",
		},
		{
			name:     "scrape interval",
			defaults: metrics.Defaults(),
			settings: "scrape_interval: 5s",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bench.yaml")
			resolve := func(content []byte) config.Plan {
				t.Helper()
				if err := os.WriteFile(path, content, 0600); err != nil {
					t.Fatal(err)
				}
				cfg, err := config.Load(path)
				if err != nil {
					t.Fatal(err)
				}
				plan, err := cfg.Resolve(tc.defaults)
				if err != nil {
					t.Fatal(err)
				}
				return plan
			}
			input := "environment: {work_dir: work, huatuo_dir: build, results_dir: runs}\n" +
				"scenarios:\n  - name: " + tc.defaults.Name + "\n    " + tc.settings + "\n"
			want := resolve([]byte(input))
			content, err := want.MarshalConfig()
			if err != nil {
				t.Fatal(err)
			}
			if got := resolve(content); !reflect.DeepEqual(got, want) {
				t.Fatalf("run settings changed after reloading:\n%s", content)
			}
		})
	}
}
