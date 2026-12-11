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

package storage

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func allowedCPUs() ([]string, error) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return nil, err
	}
	var cpus []string
	for _, line := range strings.Split(string(b), "\n") {
		mask, ok := strings.CutPrefix(line, "Cpus_allowed_list:")
		if !ok {
			continue
		}
		for _, part := range strings.Split(strings.TrimSpace(mask), ",") {
			lo, hi, ranged := strings.Cut(part, "-")
			first, err := strconv.Atoi(lo)
			if err != nil {
				return nil, err
			}
			last := first
			if ranged {
				last, err = strconv.Atoi(hi)
				if err != nil {
					return nil, err
				}
			}
			for i := first; i <= last; i++ {
				cpus = append(cpus, strconv.Itoa(i))
			}
		}
	}
	if len(cpus) == 0 {
		return nil, fmt.Errorf("empty CPU affinity")
	}
	return cpus, nil
}
