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

package impact

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

const missing = "未记录"

func field(raw, key, sep string) string {
	for _, line := range strings.Split(raw, "\n") {
		name, value, ok := strings.Cut(line, sep)
		if ok && strings.TrimSpace(name) == key {
			return strings.Trim(strings.TrimSpace(value), "\"")
		}
	}
	return ""
}

func available(value string) string {
	if value == "" || strings.HasPrefix(value, "未获取") {
		return missing
	}
	return value
}

func disks(h map[string]string) string {
	var parts []string
	raw := h["工作盘设备链"]
	legacy := raw == ""
	if legacy {
		raw = h["块设备（容量字节）"]
	}
	for _, l := range strings.Split(raw, "\n") {
		cols := strings.Fields(l)
		if len(cols) < 3 || cols[1] != "disk" {
			continue
		}
		size := 2
		if legacy {
			size = 3
		}
		if len(cols) <= size {
			continue
		}
		n, err := strconv.ParseUint(cols[size], 10, 64)
		if err != nil {
			continue
		}
		model := strings.ReplaceAll(strings.Join(cols[size+1:], " "), "\\x20", " ")
		name := strings.TrimLeft(cols[0], "|├└─`-")
		parts = append(parts, fmt.Sprintf("/dev/%s，%s，%.1f GiB", name, available(model), float64(n)/(1<<30)))
	}
	return available(strings.Join(parts, "\n"))
}

type environmentField struct {
	name  string
	value string
}

// Old archives may identify a binary by its fingerprint alone.
func softwareIdentity(version, commit, fingerprint string) string {
	var parts []string
	if available(version) != missing {
		parts = append(parts, version)
	}
	if commit != "" {
		parts = append(parts, "commit "+commit)
	}
	if len(parts) == 0 {
		if digest, _, ok := strings.Cut(fingerprint, "  "); ok {
			return "SHA-256 " + digest
		}
		return missing
	}
	return strings.Join(parts, "，")
}

func environment(m *result.Manifest) []environmentField {
	h, sw := m.Hardware, m.Software
	cpu := h["CPU / NUMA"]
	logical := field(cpu, "CPU(s)", ":")
	sockets, _ := strconv.Atoi(field(cpu, "Socket(s)", ":"))
	perSocket, _ := strconv.Atoi(field(cpu, "Core(s) per socket", ":"))
	cores := missing
	if sockets > 0 && perSocket > 0 {
		cores = fmt.Sprintf("%d 路，%d 个物理核", sockets, perSocket*sockets)
	}
	memory := missing
	fields := strings.Fields(field(h["内存"], "MemTotal", ":"))
	if len(fields) == 2 && fields[1] == "kB" {
		if n, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
			memory = fmt.Sprintf("%.1f GiB", float64(n)/(1<<20))
		}
	}
	kernel := strings.Fields(sw["内核与架构"])
	release := missing
	if len(kernel) > 1 && kernel[0] == "Linux" {
		release = kernel[1]
	}
	virt := available(h["虚拟化"])
	if virt == "none" {
		virt = "物理机"
	}
	description := []environmentField{
		{"CPU", available(field(cpu, "Architecture", ":")) + "，" + available(field(cpu, "Model name", ":")) + "，" +
			cores + "，" + available(logical) + " 个逻辑 CPU，" + available(field(cpu, "NUMA node(s)", ":")) + " 个 NUMA 节点"},
		{"内存", memory},
		{"磁盘", disks(h)},
		{"网卡", strings.Join(strings.FieldsFunc(available(h["网卡"]), func(r rune) bool {
			return r == '；' || r == '\n' || r == '\r'
		}), "<br>")},
		{"系统", available(field(sw["Linux"], "PRETTY_NAME", "=")) + "，Linux " + release + "，" + virt},
	}
	if fs := strings.Fields(sw["测试文件系统"]); len(fs) >= 2 && !strings.HasPrefix(fs[0], "未获取") {
		value := fs[1] + "，设备 " + fs[0] + "，挂载参数 " + strings.Join(fs[2:], " ")
		if m.Resources["loop direct IO"] != "" {
			value += "，loop direct I/O " + m.Resources["loop direct IO"]
		}
		description = append(description, environmentField{
			name:  "测试文件系统",
			value: value,
		})
	}
	component := "iotracing"
	if m.Plan.Name == "metrics.scrape" {
		component = "huatuo-bamai"
	}
	if m.Plan.Name == "cpu.scheduler" {
		component = "huatuo-bamai"
	} else if strings.HasPrefix(m.Plan.Name, "cpu.profiler") {
		component = "profiler"
	}
	binaryName := "sys-benchmark"
	if _, ok := sw[binaryName]; !ok {
		// Existing archives retain the old metadata key and executable identity.
		binaryName = "huatuo-benchmark"
	}
	tool := m.Plan.Tool
	if tool == "" && component == "iotracing" {
		tool = "fio"
	}
	if len(m.Plan.Programs) > 0 {
		var tools []string
		for _, program := range m.Plan.Programs {
			if program.Load != config.LoadGenerator {
				continue
			}
			name := strings.ReplaceAll(program.Tool, "{benchmark_bin}", binaryName)
			name = strings.ReplaceAll(name, "{huatuo_dir}", m.Plan.Environment.HuatuoDir)
			if program.Image != "" {
				name += " " + program.Image
			}
			tools = append(tools, name)
		}
		tool = strings.Join(tools, "; ")
	}
	version, _, _ := strings.Cut(sw[tool], "\n")
	build := strings.Fields(sw[binaryName])
	revision := missing
	if len(build) > 2 {
		revision = build[len(build)-1]
		build = build[:2]
	}
	commit := field(sw[component], "git_commit", ":")
	if i := strings.LastIndex(commit, "-g"); i >= 0 && i+2 < len(commit) {
		if _, err := strconv.ParseUint(commit[i+2:], 16, 64); err == nil {
			commit = commit[i+2:]
		}
	}
	toolHash, componentHash := sw[tool+" SHA-256"], sw[component+" SHA-256"]
	if m.Plan.Name == "iotracing" {
		for _, program := range m.Plan.Programs {
			switch program.Load {
			case config.LoadGenerator:
				toolHash = sw[program.Name+" SHA-256"]
			case config.LoadFactor:
				componentHash = sw[program.Name+" SHA-256"]
			}
		}
	}
	return append(description,
		environmentField{"测试工具", tool + " " + softwareIdentity(strings.TrimPrefix(version, tool+"-"), "", toolHash)},
		environmentField{"华佗版本", softwareIdentity(field(sw[component], "version", ":"), commit, componentHash)},
		environmentField{binaryName, available(strings.Join(build, " ")) + "，commit " + revision})
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
