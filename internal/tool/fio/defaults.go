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
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

func Defaults() config.Plan {
	plan := config.Plan{
		Name:        "iotracing",
		Method:      config.MethodFio,
		Revision:    4,
		StorageMode: config.StorageHostFile,
		Tool:        "fio",
		Rounds:      3,
		Order:       "swap_each_round",
		Warmup:      2 * time.Second,
		Duration:    15 * time.Second,
		Args:        []string{"--ioengine=libaio", "--direct=1"},
	}
	var concurrencyCases []config.IOCase
	for _, mode := range []string{"read", "write", "randread", "randwrite"} {
		depth, jobs := 16, 4
		if strings.HasPrefix(mode, "rand") {
			depth, jobs = 256, 1
		}
		fioCase := func(block string, depth, jobs int) config.IOCase {
			return config.IOCase{
				Mode:  mode,
				Block: block,
				Depth: depth,
				Jobs:  jobs,
				Options: []string{
					"--rw=" + mode, "--bs=" + block,
					"--iodepth=" + strconv.Itoa(depth), "--numjobs=" + strconv.Itoa(jobs),
				},
			}
		}
		for _, block := range []string{"4k", "16k", "64k", "256k", "1m"} {
			plan.Cases = append(plan.Cases, fioCase(block, depth, jobs))
		}
		// Both 4 KiB sweeps share the reference case already in the block-size sweep.
		for _, n := range []int{1, 2, 4, 8, 16} {
			if n != jobs {
				concurrencyCases = append(concurrencyCases, fioCase("4k", depth, n))
			}
		}
		for _, n := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256} {
			if n != depth {
				concurrencyCases = append(concurrencyCases, fioCase("4k", n, jobs))
			}
		}
	}
	plan.Cases = append(plan.Cases, concurrencyCases...)
	return plan
}
