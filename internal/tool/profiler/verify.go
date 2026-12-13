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

package profiler

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func Verify(raw, name string, processes []host.Process, symbols []string) (measurement.ProfileEvidence, error) {
	evidence := measurement.ProfileEvidence{
		Program: name,
		Kind:    "folded stacks",
	}
	for _, p := range processes {
		evidence.PIDs = append(evidence.PIDs, p.PID)
	}
	matched := false
	matchedPIDs := map[int]bool{}
	err := filepath.WalkDir(raw, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || (!strings.HasSuffix(path, ".folded") && !strings.HasSuffix(path, ".collapsed")) {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("profile output cannot be a symlink: %s", path)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		weight := uint64(0)
		for scanner.Scan() {
			stack, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
			if !ok {
				continue
			}
			// Folded stacks may contain spaces; the final token is the weight.
			line := strings.TrimSpace(scanner.Text())
			index := strings.LastIndexByte(line, ' ')
			if index < 0 {
				continue
			}
			stack, value = line[:index], line[index+1:]
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil || n == 0 {
				continue
			}
			if ^uint64(0)-weight < n {
				return fmt.Errorf("profile weight overflow")
			}
			weight += n
			_, frames, _ := strings.Cut(stack, ";")
			for _, symbol := range symbols {
				if strings.Contains(frames, symbol) {
					matched = true
					for _, process := range processes {
						if strings.Contains(stack, fmt.Sprintf("process %d;", process.PID)) {
							matchedPIDs[process.PID] = true
						}
					}
				}
			}
		}
		if err = scanner.Err(); err != nil {
			return err
		}
		if weight > 0 {
			evidence.Files = append(evidence.Files, path)
			evidence.Weight += weight
		}
		return nil
	})
	if err != nil {
		return evidence, err
	}
	if len(evidence.Files) == 0 || !matched {
		return evidence, fmt.Errorf("factor %s has no verified business stacks (%d files, weight %d) in %s; check PID namespace, attach permissions and symbol support", name, len(evidence.Files), evidence.Weight, raw)
	}
	if len(processes) > 1 && len(matchedPIDs) != len(processes) {
		return evidence, fmt.Errorf("factor %s did not produce business stacks for all %d processes", name, len(processes))
	}
	return evidence, nil
}
