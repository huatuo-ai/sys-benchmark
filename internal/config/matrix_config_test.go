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
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/huatuo-ai/sys-benchmark/internal/benchmarks/storage"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func TestIOMatrices(t *testing.T) {
	for _, tt := range []struct {
		name         string
		count, large int
	}{
		{
			name:  "bench.example.yaml",
			count: 68,
		},
		{
			name:  "bench.full.yaml",
			count: 180,
			large: 60,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := config.Load(filepath.Join("..", "..", "configs", tt.name))
			if err != nil {
				t.Fatal(err)
			}
			p, err := cfg.Resolve(storage.Defaults())
			if err != nil {
				t.Fatal(err)
			}
			type dims struct {
				mode, block string
				depth, jobs int
			}
			unique := map[dims]bool{}
			var large int
			for _, c := range p.Cases {
				if !slices.Contains([]string{"4k", "16k", "64k", "256k", "1m"}, c.Block) {
					t.Fatalf("unexpected block size %q", c.Block)
				}
				parsed, err := config.DescribeIO(append(slices.Clone(p.Args), c.Options...))
				if err != nil || parsed.Mode != c.Mode || parsed.Block != c.Block || parsed.Jobs != c.Jobs || parsed.Depth != c.Depth {
					t.Fatalf("archived case disagrees with fio args: %+v", c)
				}
				unique[dims{
					mode:  c.Mode,
					block: c.Block,
					depth: c.Depth,
					jobs:  c.Jobs,
				}] = true
				if c.Jobs > 20 {
					large++
				}
			}
			if tt.name == "bench.example.yaml" {
				for _, mode := range []string{"read", "write", "randread", "randwrite"} {
					depth, jobs := 16, 4
					if mode == "randread" || mode == "randwrite" {
						depth, jobs = 256, 1
					}
					for _, block := range []string{"4k", "16k", "64k", "256k", "1m"} {
						if !unique[dims{mode, block, depth, jobs}] {
							t.Errorf("%s missing block size %s at depth %d, jobs %d", mode, block, depth, jobs)
						}
					}
					for _, n := range []int{1, 2, 4, 8, 16} {
						if !unique[dims{mode, "4k", depth, n}] {
							t.Errorf("%s missing %d jobs at 4 KiB, depth %d", mode, n, depth)
						}
					}
					for _, n := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256} {
						if !unique[dims{mode, "4k", n, jobs}] {
							t.Errorf("%s missing depth %d at 4 KiB, jobs %d", mode, n, jobs)
						}
					}
				}
			}
			again, err := cfg.Resolve(storage.Defaults())
			if err != nil || !reflect.DeepEqual(p, again) || len(unique) != tt.count || len(p.Cases) != tt.count || large != tt.large {
				t.Fatalf("cases=%d unique=%d jobs>20=%d, err=%v", len(p.Cases), len(unique), large, err)
			}
		})
	}
}

func TestMatrixValidation(t *testing.T) {
	for _, m := range []config.Matrix{
		{}, {"--bs": {}}, {"--device": {"sda"}}, {"--rw": {"unknown"}}, {"--numjobs": {"-1"}},
		{"--iodepth": {"2", "02"}}, {"--bs": {"4096", "4k"}}, {"--bs": {"0k"}}, {"--rw": {"read", "read"}},
	} {
		if _, err := m.Expand(nil); err == nil {
			t.Errorf("accepted invalid matrix %+v", m)
		}
	}
	m := config.Matrix{"--rw": {"read", "write"}}
	if _, err := m.Expand([]string{"--readwrite", "rw"}); err == nil {
		t.Fatal("accepted overlapping option")
	}
	cases, err := m.Expand([]string{"--numjobs", "4"})
	if err != nil || len(cases) != 2 || cases[1].Jobs != 4 || cases[1].Mode != "write" {
		t.Fatalf("%+v, %v", cases, err)
	}
}
