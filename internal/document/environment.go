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

package document

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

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
	value = strings.TrimSpace(value)
	if value == "-" || strings.HasPrefix(value, "未获取") {
		return ""
	}
	return value
}

func disks(m *measurement.Manifest) string {
	var parts []string
	raw := m.Hardware["工作盘设备链"]
	for _, l := range strings.Split(raw, "\n") {
		cols := strings.Fields(l)
		if len(cols) < 3 || cols[1] != "disk" {
			continue
		}
		size := 2
		if len(cols) <= size {
			continue
		}
		n, err := strconv.ParseUint(cols[size], 10, 64)
		if err != nil {
			continue
		}
		model := strings.ReplaceAll(strings.Join(cols[size+1:], " "), "\\x20", " ")
		name := strings.TrimLeft(cols[0], "|├└─`-")
		description := "/dev/" + name
		if model = available(model); model != "" {
			description += "，" + model
		}
		parts = append(parts, fmt.Sprintf("%s，%.1f GiB", description, float64(n)/(1<<30)))
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}

	// Shared filesystems expose a mount source rather than a local block device.
	for _, line := range strings.Split(m.Software["工作盘挂载"], "\n") {
		columns := strings.Fields(line)
		if len(columns) >= 3 && strings.HasPrefix(columns[0], "/") {
			return fmt.Sprintf("%s，来源 %s，挂载点 %s", columns[2], columns[1], columns[0])
		}
	}
	return ""
}

type environmentField struct {
	name  string
	value string
}

// Display a fingerprint when no version string is available.
func softwareIdentity(version, fingerprint string) string {
	if version = available(version); version != "" {
		return version
	}
	if digest, _, ok := strings.Cut(fingerprint, "  "); ok {
		return "SHA-256 " + digest
	}
	return ""
}

func environment(m *measurement.Manifest) []environmentField {
	h, sw := m.Hardware, m.Software
	cpu := h["CPU / NUMA"]
	logical := field(cpu, "CPU(s)", ":")
	sockets, _ := strconv.Atoi(field(cpu, "Socket(s)", ":"))
	perSocket, _ := strconv.Atoi(field(cpu, "Core(s) per socket", ":"))
	var cpuParts []string
	if architecture := available(field(cpu, "Architecture", ":")); architecture != "" {
		cpuParts = append(cpuParts, architecture)
	}
	model := available(field(cpu, "Model name", ":"))
	if model == "" {
		model = available(field(cpu, "Vendor ID", ":"))
	}
	if model != "" {
		cpuParts = append(cpuParts, model)
	}
	if sockets > 0 && perSocket > 0 {
		cpuParts = append(cpuParts, fmt.Sprintf("%d 路，%d 个物理核", sockets, perSocket*sockets))
	}
	if logical = available(logical); logical != "" {
		cpuParts = append(cpuParts, logical+" 个逻辑 CPU")
	}
	if nodes := available(field(cpu, "NUMA node(s)", ":")); nodes != "" {
		cpuParts = append(cpuParts, nodes+" 个 NUMA 节点")
	}
	memory := ""
	fields := strings.Fields(field(h["内存"], "MemTotal", ":"))
	if len(fields) == 2 && fields[1] == "kB" {
		if n, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
			memory = fmt.Sprintf("%.1f GiB", float64(n)/(1<<20))
		}
	}
	kernel := strings.Fields(sw["内核与架构"])
	release := ""
	if len(kernel) > 1 && kernel[0] == "Linux" {
		release = "Linux " + kernel[1]
	}
	virt := available(h["虚拟化"])
	if virt == "none" {
		virt = "物理机"
	}
	var systemParts []string
	for _, value := range []string{available(field(sw["Linux"], "PRETTY_NAME", "=")), release, virt} {
		if value != "" {
			systemParts = append(systemParts, value)
		}
	}
	var description []environmentField
	for _, entry := range []environmentField{
		{
			name:  "CPU",
			value: strings.Join(cpuParts, "，"),
		},
		{
			name:  "内存",
			value: memory,
		},
		{
			name:  "磁盘",
			value: disks(m),
		},
		{
			name:  "网卡",
			value: strings.Join(strings.FieldsFunc(available(h["网卡"]), func(r rune) bool { return r == '；' || r == '\n' || r == '\r' }), "<br>"),
		},
		{
			name:  "系统",
			value: strings.Join(systemParts, "，"),
		},
	} {
		if entry.value != "" {
			description = append(description, entry)
		}
	}
	if fs := strings.Fields(sw["测试文件系统"]); len(fs) >= 2 && !strings.HasPrefix(fs[0], "未获取") {
		value := fs[1] + "，设备 " + fs[0] + "，挂载参数 " + strings.Join(fs[2:], " ")
		description = append(description, environmentField{
			name:  "测试文件系统",
			value: value,
		})
	}
	for _, program := range m.Plan.Programs {
		if program.Image != "" {
			description = append(description, environmentField{
				name:  "测试工具",
				value: program.Image,
			})
			continue
		}

		identity := m.Plan.Tools[program.Name]
		version := available(identity.Version)
		if version == "" {
			version = available(sw[program.Name+" version"])
		}
		value := softwareIdentity(version, sw[program.Name+" SHA-256"])
		if value == "" {
			value = program.Tool
		} else if kind := string(identity.Kind); kind != "" && !strings.HasPrefix(value, kind) {
			value = kind + ": " + value
		}
		description = append(description, environmentField{
			name:  program.Name + " (" + string(program.Load) + ")",
			value: value,
		})
	}
	if version := available(sw["sys-benchmark"]); version != "" {
		description = append(description, environmentField{
			name:  "sys-benchmark",
			value: version,
		})
	}
	return description
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
