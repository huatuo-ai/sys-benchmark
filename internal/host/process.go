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

package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

type Process struct {
	PID         int    `json:"pid"`
	BootID      string `json:"boot_id"`
	StartTicks  string `json:"start_ticks"`
	CPU         uint64 `json:"cpu_ticks"`
	ChildrenCPU uint64 `json:"reaped_children_cpu_ticks,omitempty"`
	RSS         uint64 `json:"rss_bytes"`
}

func ReadProcess(pid int) (Process, error) {
	p := Process{PID: pid}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return p, err
	}
	p.BootID = strings.TrimSpace(string(boot))
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return p, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return p, fmt.Errorf("invalid proc stat for %d", pid)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 22 {
		return p, fmt.Errorf("invalid proc stat for %d", pid)
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return p, fmt.Errorf("process %d is not running: %w", pid, os.ErrProcessDone)
	}
	user, e1 := strconv.ParseUint(fields[11], 10, 64)
	system, e2 := strconv.ParseUint(fields[12], 10, 64)
	rss, e3 := strconv.ParseUint(fields[21], 10, 64)
	childUser, e4 := strconv.ParseUint(fields[13], 10, 64)
	childSystem, e5 := strconv.ParseUint(fields[14], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil {
		return p, fmt.Errorf("invalid process counters for %d", pid)
	}
	p.StartTicks = fields[19]
	p.CPU = user + system
	p.ChildrenCPU = childUser + childSystem
	p.RSS = rss * uint64(os.Getpagesize())
	return p, nil
}

// ProcessTree checks the root identity and walks parent relationships from one
// descendant tree. Selection uses the actual command line, including JVM main class.
func ProcessTree(root Process, contains string) ([]Process, error) {
	current, err := ReadProcess(root.PID)
	if err != nil {
		return nil, err
	}
	if current.BootID != root.BootID || current.StartTicks != root.StartTicks {
		return nil, fmt.Errorf("business root %d changed identity", root.PID)
	}
	// Child lists belong to individual threads; walking only this tree avoids
	// scanning every process on the benchmark host in each observation.
	selected := map[int]bool{root.PID: true}
	queue := []int{root.PID}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		files, err := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, word := range strings.Fields(string(data)) {
				child, err := strconv.Atoi(word)
				if err != nil || child <= 0 {
					return nil, fmt.Errorf("invalid process child in %s", file)
				}
				if !selected[child] {
					selected[child] = true
					queue = append(queue, child)
				}
			}
		}
	}
	var pids []int
	for pid := range selected {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	var processes []Process
	for _, pid := range pids {
		if contains != "" {
			data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
			if os.IsNotExist(err) && pid != root.PID {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !strings.Contains(string(data), contains) {
				continue
			}
		}
		process, err := ReadProcess(pid)
		if err != nil {
			if pid != root.PID && (os.IsNotExist(err) || errors.Is(err, os.ErrProcessDone)) {
				continue
			}
			return nil, err
		}
		processes = append(processes, process)
	}
	return processes, nil
}

func AllowedCPUs() ([]int, error) {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			return config.ParseCPUs(strings.TrimSpace(value))
		}
	}
	return nil, fmt.Errorf("no allowed cpu set in proc status")
}

func CPUSet(requested string) (string, error) {
	allowed, err := AllowedCPUs()
	if err != nil {
		return "", err
	}
	cpus := allowed
	if requested != "" {
		cpus, err = config.ParseCPUs(requested)
		if err != nil {
			return "", err
		}
	}
	available := map[int]bool{}
	for _, cpu := range allowed {
		available[cpu] = true
	}
	var values []string
	for _, cpu := range cpus {
		if !available[cpu] {
			return "", fmt.Errorf("cpu %d is not allowed on this host", cpu)
		}
		values = append(values, strconv.Itoa(cpu))
	}
	return strings.Join(values, ","), nil
}

type Observation struct {
	At        time.Time            `json:"at"`
	HostCPU   uint64               `json:"host_cpu_ticks"`
	Switches  uint64               `json:"context_switches"`
	Processes map[string][]Process `json:"processes"`
}

func Observe(processes map[string][]Process, trees map[string]Process) (Observation, error) {
	sample := Observation{At: time.Now(), Processes: make(map[string][]Process)}
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return sample, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "cpu" {
			for _, index := range []int{1, 2, 3, 6, 7, 8} {
				if index < len(fields) {
					n, e := strconv.ParseUint(fields[index], 10, 64)
					if e != nil {
						return sample, e
					}
					sample.HostCPU += n
				}
			}
		}
		if fields[0] == "ctxt" {
			sample.Switches, err = strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return sample, err
			}
		}
	}
	for name, identities := range processes {
		for _, identity := range identities {
			p, err := ReadProcess(identity.PID)
			if err != nil {
				return sample, err
			}
			if p.BootID != identity.BootID || p.StartTicks != identity.StartTicks {
				return sample, fmt.Errorf("program %s process %d changed identity", name, p.PID)
			}
			sample.Processes[name] = append(sample.Processes[name], p)
		}
	}
	for name, root := range trees {
		children, err := ProcessTree(root, "")
		if err != nil {
			return sample, err
		}
		total := root
		total.CPU, total.ChildrenCPU, total.RSS = 0, 0, 0
		for _, child := range children {
			total.CPU += child.CPU + child.ChildrenCPU
			total.RSS += child.RSS
		}
		sample.Processes[name] = []Process{total}
	}
	return sample, nil
}
