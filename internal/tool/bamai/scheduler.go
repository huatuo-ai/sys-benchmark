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

package bamai

import (
	"context"
	"debug/elf"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/execution"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"

	"github.com/pelletier/go-toml/v2"
)

func schedulerConfigPath(args []string, variables map[string]string) (string, error) {
	file, ok := config.Option(args, "--config")
	if !ok || file == "" {
		return "", fmt.Errorf("scheduler requires explicit --config")
	}
	file, err := config.Render(file, variables)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(file) {
		return file, nil
	}
	dir, ok := config.Option(args, "--config-dir")
	if !ok || dir == "" {
		return "", fmt.Errorf("relative bamai --config requires --config-dir")
	}
	dir, err = config.Render(dir, variables)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("relative bamai --config requires absolute --config-dir")
	}
	return filepath.Join(dir, file), nil
}

// PrepareScheduler copies profiles needing node-specific kubelet settings into
// the runtime directory, leaving the source configuration unchanged.
func PrepareScheduler(program config.Program, variables map[string]string) (config.Program, error) {
	path, err := schedulerConfigPath(program.Args, variables)
	if err != nil {
		return program, err
	}
	name := filepath.Base(path)
	disable, _ := config.Option(program.Args, "--disable-kubelet")
	if disable != "false" || (name != "scheduler-sched-blame.conf" && name != "scheduler-combined.conf") {
		return program, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return program, fmt.Errorf("read scheduler configuration %s: %w", path, err)
	}
	settings, err := kubeletSyncConfig(filepath.Join(variables["evaluated_tool_dir"], "conf", "huatuo-bamai.conf"))
	if err != nil {
		return program, err
	}
	runtimeDir := variables["runtime_dir"]
	if !filepath.IsAbs(runtimeDir) {
		return program, fmt.Errorf("scheduler runtime_dir must be absolute, got %q", runtimeDir)
	}
	dir := filepath.Join(runtimeDir, program.Name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return program, fmt.Errorf("create scheduler runtime directory %s: %w", dir, err)
	}
	path = filepath.Join(dir, name)
	if err := os.WriteFile(path, append(data, settings...), 0600); err != nil {
		return program, fmt.Errorf("write scheduler configuration %s: %w", path, err)
	}
	program.Args = slices.Clone(program.Args)
	for i, arg := range program.Args {
		switch {
		case arg == "--config" && i+1 < len(program.Args):
			program.Args[i+1] = path
		case strings.HasPrefix(arg, "--config="):
			program.Args[i] = "--config=" + path
		}
	}
	return program, nil
}

func kubeletSyncConfig(path string) ([]byte, error) {
	var settings struct {
		Pod struct {
			KubeletSync struct {
				Mode           string
				KubeletAddress string `toml:",omitempty"`
				CredentialFile string `toml:",omitempty"`
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read node kubelet sync settings: %w", err)
	}
	if err := toml.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("read kubelet sync settings from %s: %w", path, err)
	}
	if mode := settings.Pod.KubeletSync.Mode; mode == "" || mode == "Disabled" {
		return nil, fmt.Errorf("sched-blame requires an enabled Pod.KubeletSync.Mode in %s", path)
	}
	return toml.Marshal(settings)
}

type schedulerSnapshot struct {
	At         time.Time         `json:"at"`
	Collectors []string          `json:"collectors"`
	Attached   map[int]string    `json:"attached_programs"`
	Objects    map[string]string `json:"object_sha256"`
}

func schedulerProof(ctx context.Context, rec *measurement.Archive, process *execution.Process, program config.Program, variables map[string]string, raw, phase string, round int, group string) (schedulerSnapshot, error) {
	var snapshot schedulerSnapshot
	if err := process.Alive(); err != nil {
		return snapshot, err
	}
	current, err := host.ReadProcess(process.Identity.PID)
	if err != nil || current.StartTicks != process.Identity.StartTicks || current.BootID != process.Identity.BootID {
		return snapshot, fmt.Errorf("scheduler process identity changed")
	}
	args := process.Argv
	file, err := schedulerConfigPath(args, variables)
	if err != nil {
		return snapshot, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return snapshot, err
	}
	configuration := data
	var conf struct{ BlackList []string }
	if err = toml.Unmarshal(data, &conf); err != nil {
		return snapshot, err
	}
	bpf, ok := config.Option(args, "--bpf-dir")
	if !ok || !filepath.IsAbs(bpf) {
		return snapshot, fmt.Errorf("scheduler requires explicit absolute --bpf-dir")
	}
	expected := map[string]int{}
	snapshot.Objects = map[string]string{}
	for name, object := range map[string]string{"sched_tick": "sched_tick.o", "runqlat": "cpu_runqlat_tracing.o", "sched-blame": "sched_blame.o"} {
		if slices.Contains(conf.BlackList, name) {
			continue
		}
		snapshot.Collectors = append(snapshot.Collectors, name)
		path := filepath.Join(bpf, object)
		fingerprint, err := host.Fingerprint(path)
		if err != nil {
			return snapshot, fmt.Errorf("scheduler collector %s requires %s: %w", name, path, err)
		}
		snapshot.Objects[object] = fingerprint
		f, err := elf.Open(path)
		if err != nil {
			return snapshot, err
		}
		symbols, symbolErr := f.Symbols()
		for _, symbol := range symbols {
			if elf.ST_TYPE(symbol.Info) != elf.STT_FUNC || int(symbol.Section) >= len(f.Sections) {
				continue
			}
			section := f.Sections[symbol.Section].Name
			if section == ".text" || !strings.Contains(section, "/") {
				continue
			}
			// bpftool reports full BTF function names, including names longer
			// than the kernel's short object name. Match the ELF symbol exactly.
			expected[symbol.Name]++
		}
		f.Close()
		if symbolErr != nil {
			return snapshot, symbolErr
		}
	}
	if len(expected) == 0 {
		return snapshot, fmt.Errorf("scheduler config enables no supported BPF collector")
	}
	slices.Sort(snapshot.Collectors)
	// A loaded BPF program alone is insufficient: its attachment must be owned by
	// this exact bamai PID through a bpf-link or perf-event descriptor.
	attached := map[int]bool{}
	files, err := filepath.Glob(fmt.Sprintf("/proc/%d/fdinfo/*", process.Identity.PID))
	if err != nil {
		return snapshot, err
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return snapshot, err
		}
		text := string(data)
		isLink := strings.Contains(text, "link_type:") || strings.Contains(text, "link_id:")
		for _, line := range strings.Split(text, "\n") {
			key, value, _ := strings.Cut(line, ":")
			if key != "bpf_prog_id" && !(key == "prog_id" && isLink) {
				continue
			}
			id, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || id <= 0 {
				return snapshot, fmt.Errorf("invalid attached BPF program ID in %s", file)
			}
			attached[id] = true
		}
	}
	if len(attached) == 0 {
		return snapshot, fmt.Errorf("scheduler has no owned BPF attachment descriptors")
	}
	probe, err := (&execution.Executor{
		Archive: rec,
		Round:   round,
		Group:   group,
	}).Start(ctx, config.Program{
		Name: program.Name + ".attachments",
		Load: config.LoadFactor,
		Tool: "bpftool",
		Args: []string{"--json", "prog", "show"},
	}, variables, filepath.Join(raw, phase))
	if err != nil {
		return snapshot, err
	}
	if err = probe.Wait(ctx); err != nil {
		return snapshot, err
	}
	data, err = os.ReadFile(probe.Stdout)
	if err != nil {
		return snapshot, err
	}
	var programs []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err = json.Unmarshal(data, &programs); err != nil {
		return snapshot, err
	}
	snapshot.Attached = map[int]string{}
	counts := map[string]int{}
	for _, program := range programs {
		if attached[program.ID] {
			snapshot.Attached[program.ID] = program.Name
			counts[program.Name]++
		}
	}
	for name, count := range expected {
		if counts[name] < count {
			return snapshot, fmt.Errorf("scheduler BPF program %s: attached %d, require %d", name, counts[name], count)
		}
	}
	snapshot.At = time.Now()
	if err = os.WriteFile(filepath.Join(raw, "scheduler.conf"), configuration, 0600); err != nil {
		return snapshot, err
	}
	return snapshot, nil
}

func WaitScheduler(ctx context.Context, rec *measurement.Archive, process *execution.Process, program config.Program, variables map[string]string, raw string, round int, group string) error {
	ready, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for attempt := 0; ; attempt++ {
		snapshot, err := schedulerProof(ready, rec, process, program, variables, raw, fmt.Sprintf("ready-%d", attempt), round, group)
		if err == nil {
			return measurement.Save(filepath.Join(raw, "attachments-start.json"), snapshot)
		}
		if live := process.Alive(); live != nil {
			return live
		}
		select {
		case <-ready.Done():
			return fmt.Errorf("scheduler readiness: %w: %v", ready.Err(), err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func VerifyScheduler(ctx context.Context, rec *measurement.Archive, process *execution.Process, program config.Program, variables map[string]string, raw string, round int, group string) (measurement.ProfileEvidence, error) {
	evidence := measurement.ProfileEvidence{
		Program: program.Name,
		Kind:    "BPF attachments",
		PIDs:    []int{process.Identity.PID},
	}
	var first schedulerSnapshot
	if err := measurement.Load(filepath.Join(raw, "attachments-start.json"), &first); err != nil {
		return evidence, err
	}
	last, err := schedulerProof(ctx, rec, process, program, variables, raw, "end", round, group)
	if err != nil {
		return evidence, err
	}
	if len(first.Attached) != len(last.Attached) {
		return evidence, fmt.Errorf("scheduler BPF attachment set changed during measurement")
	}
	for id, name := range first.Attached {
		if last.Attached[id] != name {
			return evidence, fmt.Errorf("scheduler BPF program %d restarted or detached during measurement", id)
		}
	}
	path := filepath.Join(raw, "attachments-end.json")
	if err = measurement.Save(path, last); err != nil {
		return evidence, err
	}
	evidence.Files = []string{filepath.Join(raw, "attachments-start.json"), path}
	evidence.Weight = uint64(len(last.Attached))
	return evidence, nil
}

// PreflightScheduler verifies the selected configuration and enabled BPF objects
// before any business service or dataset is created.
func PreflightScheduler(program config.Program, variables map[string]string) (map[string]string, error) {
	program, err := PrepareScheduler(program, variables)
	if err != nil {
		return nil, err
	}
	var args []string
	for _, arg := range program.Args {
		value, err := config.Render(arg, variables)
		if err != nil {
			return nil, err
		}
		args = append(args, value)
	}
	file, err := schedulerConfigPath(program.Args, variables)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var conf struct{ BlackList []string }
	if err := toml.Unmarshal(data, &conf); err != nil {
		return nil, err
	}
	bpf, ok := config.Option(args, "--bpf-dir")
	if !ok {
		return nil, fmt.Errorf("scheduler requires --bpf-dir")
	}
	identities := make(map[string]string)
	for name, object := range map[string]string{"sched_tick": "sched_tick.o", "runqlat": "cpu_runqlat_tracing.o", "sched-blame": "sched_blame.o"} {
		if slices.Contains(conf.BlackList, name) {
			continue
		}
		path := filepath.Join(bpf, object)
		fingerprint, err := host.Fingerprint(path)
		if err != nil {
			return nil, err
		}
		identities[path+" SHA-256"] = fingerprint
	}
	if len(identities) == 0 {
		return nil, fmt.Errorf("scheduler configuration enables no supported collector")
	}
	fingerprint, err := host.Fingerprint(file)
	if err != nil {
		return nil, err
	}
	identities[file+" SHA-256"] = fingerprint
	return identities, nil
}
