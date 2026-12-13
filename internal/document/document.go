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
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func cell(value string) string {
	return strings.NewReplacer("|", "\\|", "\n", "；", "\r", "").Replace(strings.TrimSpace(value))
}

func writeMarkdown(b *bytes.Buffer, m *measurement.Manifest, s *measurement.Summary, data *runComparison, rules *chartRules, gallery string, archiveLink func(string) string) {
	reportTime := m.Started
	for _, sample := range s.Samples {
		if sample.Finished.After(reportTime) {
			reportTime = sample.Finished
		}
	}
	fmt.Fprintf(b, "# %s 性能影响测试报告\n\n报告时间　%s\n", m.Plan.Name, reportTime.Format("2006-01-02 15:04:05 MST"))
	status := "测量结果已归档"
	if s.Error != "" {
		status = "存在失败或中断，保留已验证结果"
	}
	fmt.Fprintf(b, "\n运行编号　%s\n\n报告状态　%s\n", cell(m.ID), status)

	fmt.Fprint(b, "\n## 1. 测试环境\n\n| 项目 | 配置 |\n|---|---|\n")
	for _, field := range environment(m) {
		fmt.Fprintf(b, "| %s | %s |\n", cell(field.name), cell(strings.ReplaceAll(field.value, "\n", "<br>")))
	}
	fmt.Fprintf(b, "\n## 2. 测试方法\n\n每个组合 %d 轮，每组预热 %s，正式测量 %s。轮内配对，逐轮交换先后。\n\n基线测试为%s。对比条件为%s。\n", m.Plan.Rounds, m.Plan.Warmup, m.Plan.Duration, m.Baseline, m.Candidate)
	if m.Plan.StorageMode != "" && m.Plan.StorageMode != config.StorageHostFile {
		fmt.Fprintf(b, "\n- 存储模式　%s", cell(string(m.Plan.StorageMode)))
	}
	for _, key := range []string{"CPU 分配顺序", "cpu", "device", "测试文件", "启动时序", "背景容器数", "Redis 地址", "抓取间隔"} {
		if value := m.Resources[key]; value != "" {
			label := key
			switch key {
			case "cpu":
				label = "绑定 CPU"
			case "device":
				label = "追踪设备号"
			}
			fmt.Fprintf(b, "\n- %s　%s", label, cell(value))
		}
	}
	fmt.Fprintf(b, "\n\n在生效配置所在目录执行 `sys-benchmark run %s --config bench.yaml` 可重新运行该计划。\n", m.Plan.Name)
	if len(m.Plan.Cases) > 0 {
		matrixMethod(b, m)
	} else {
		fmt.Fprintf(b, "\n计划 %d 个负载组合。\n", len(data.cases))
		if len(m.Plan.Programs) > 0 {
			fmt.Fprint(b, "\n| 程序 | 职责 | 工具 | CPU 分配 |\n|---|---|---|---|\n")
			for _, program := range m.Plan.Programs {
				cpus := program.CPUs
				if cpus == "" {
					cpus = "进程可用 CPU"
				}
				fmt.Fprintf(b, "| %s | %s | %s | %s |\n", cell(program.Name), cell(string(program.Load)), cell(program.Tool), cell(cpus))
			}
		}
	}
	fmt.Fprint(b, "\n指标按相同有效配对求算术平均；P99 表示各轮 P99 的均值，并非合并分布的整体 P99。变化幅度不代表统计显著性。\n")
	method(b, m, s)
	fmt.Fprint(b, "\n## 3. 结果分析\n")
	if s.Error != "" {
		fmt.Fprintf(b, "\n失败原因　%s\n", cell(s.Error))
	}
	b.WriteString(gallery)
	analysisTables(b, m, s, data, rules)
	for _, sample := range s.Samples {
		for _, absence := range sample.Missing {
			label := absence.Key.ID
			if m.Description != nil {
				for _, definition := range m.Description.Definitions {
					if definition.Key == absence.Key {
						label = definition.Label + " (" + definition.Unit + ")"
						break
					}
				}
			}
			fmt.Fprintf(b, "\n- 组合 %d / 第 %d 轮 / %s：%s / %s / %s：%s。\n", sample.Case, sample.Round, cell(sample.Group), cell(absence.Key.Program), cell(absence.Key.Series), cell(label), cell(absence.Reason))
		}
	}

	diagnosticTable(b, m, s)
	writeRetests(b, s.Retest, archiveLink)
	fmt.Fprintf(b, "\n[生效配置](%s) · [各轮命令](%s)\n", archiveLink("bench.yaml"), archiveLink("manifest.json"))
}

// List the planned values; the summary table shows which tuples were selected.
func matrixMethod(b *bytes.Buffer, m *measurement.Manifest) {
	var modes, blocks, depths, jobs []string
	add := func(list *[]string, value string) {
		if !slices.Contains(*list, value) {
			*list = append(*list, value)
		}
	}
	for _, c := range m.Plan.Cases {
		add(&modes, modeName(c.Mode))
		add(&blocks, blockLabel(c.Block))
		add(&depths, strconv.Itoa(c.Depth))
		add(&jobs, strconv.Itoa(c.Jobs))
	}
	fmt.Fprintf(b, "\n计划 %d 个 I/O 组合。\n\n- 测试模式　%s\n- 每 job 队列深度　%s\n- 块大小　%s\n- jobs 数　%s\n", len(m.Plan.Cases), strings.Join(modes, "、"), strings.Join(depths, "、"), strings.Join(blocks, "、"), strings.Join(jobs, "、"))
}

// Show the first measured combination, with complete commands available in the manifest.
func method(b *bytes.Buffer, m *measurement.Manifest, s *measurement.Summary) {
	first := 0
	for _, cmd := range m.Commands {
		if cmd.Round == 1 {
			first = cmd.Case
			break
		}
	}
	for _, group := range []struct{ key, title string }{
		{
			key:   "",
			title: "环境准备",
		}, {
			key:   "baseline",
			title: "基线测试示例",
		}, {
			key:   "candidate",
			title: "影响测试示例",
		},
	} {
		var lines []string
		var backgroundPID string
		for _, cmd := range m.Commands {
			if cmd.Attempt != "" || cmd.Group != group.key || cmd.Round > 1 || cmd.Round == 1 && cmd.Case != first {
				continue
			}
			argv := cmd.Argv
			if len(argv) > 3 && filepath.Base(argv[0]) == "taskset" && argv[1] == "-c" {
				argv = argv[3:]
			}
			if len(argv) == 0 {
				continue
			}
			switch filepath.Base(argv[0]) {
			case "docker":
				if len(argv) < 2 {
					continue
				}
				switch argv[1] {
				case "create", "start", "exec":
				case "network":
					if len(argv) < 3 || argv[2] != "create" {
						continue
					}
				default:
					continue
				}
			case "bpftool", "findmnt", "lscpu", "lsblk", "getconf", "uname":
				continue
			}
			line := commandLine(cmd.Argv)
			if len(argv) > 0 && group.key != "" {
				switch {
				case m.Plan.Method == config.MethodFio && filepath.Base(argv[0]) == "iotracing":
					backgroundPID = "tracer_pid"
					line += " &\ntracer_pid=$!\n# 执行器确认 iotracing 就绪后，在统一时间启动 fio"
				case m.Plan.Method == config.MethodScrape && filepath.Base(argv[0]) == "huatuo-bamai":
					backgroundPID = "bamai_pid"
					line += " &\nbamai_pid=$!\n# 执行器等待 /readyz 就绪后运行负载"
				}
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			continue
		}
		finished := false
		for _, sample := range s.Samples {
			if sample.Case == first && sample.Round == 1 && sample.Group == group.key && sample.Error == "" {
				finished = true
				break
			}
		}
		if finished && backgroundPID != "" {
			lines = append(lines, "kill -TERM \"$"+backgroundPID+"\"", "wait \"$"+backgroundPID+"\"")
		}
		fmt.Fprintf(b, "\n### %s\n\n```sh\n%s\n```\n", group.title, strings.Join(lines, "\n"))
	}
}

var plainWord = regexp.MustCompile(`^[a-zA-Z0-9_./=,:+-]+$`)

// Wrap long argument lists at shell word boundaries without changing argv.
func commandLine(argv []string) string {
	var b strings.Builder
	width := 0
	for i, word := range argv {
		if !plainWord.MatchString(word) {
			word = "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
		}
		if i > 0 {
			if width+len(word) > 96 {
				b.WriteString(" " + string('\\') + "\n    ")
				width = 4
			} else {
				b.WriteByte(' ')
				width++
			}
		}
		b.WriteString(word)
		width += len(word)
	}
	return b.String()
}

func diagnosticTable(b *bytes.Buffer, m *measurement.Manifest, s *measurement.Summary) {
	present := false
	for _, sample := range s.Samples {
		if len(sample.Diagnostics) > 0 || len(sample.Profiles) > 0 {
			present = true
		}
	}
	if !present {
		return
	}
	fmt.Fprint(b, "\n### 影响因素诊断\n\n仅 candidate 存在的观测成本单独展示，不计算基线为零的百分比。\n\n| 组合 | 轮次 | 指标 | 数值 |\n|---:|---:|---|---:|\n")
	for _, sample := range s.Samples {
		for _, key := range keys(sample.Diagnostics) {
			label := key
			if m.Description != nil {
				for _, definition := range m.Description.Definitions {
					if definition.Key.String() == key {
						label = definition.Key.Program + " / " + definition.Label + " (" + definition.Unit + ")"
						break
					}
				}
			}
			fmt.Fprintf(b, "| %d | %d | %s | %.4f |\n", sample.Case, sample.Round, cell(label), sample.Diagnostics[key])
		}
	}
	for _, sample := range s.Samples {
		for _, evidence := range sample.Profiles {
			kind := evidence.Kind
			if kind == "" {
				kind = "folded stacks"
			}
			fmt.Fprintf(b, "\n- 组合 %d / 第 %d 轮：%s，PID %v，证据类型 %s，数量／权重 %d，产物 %d 个。\n", sample.Case, sample.Round, cell(evidence.Program), evidence.PIDs, cell(kind), evidence.Weight, len(evidence.Files))
		}
	}
}

func writeRetests(b *bytes.Buffer, ledger *measurement.RetestLog, archiveLink func(string) string) {
	if ledger == nil {
		return
	}
	fmt.Fprintf(b, "\n### 自动复核\n\n均值阈值 %g%%，单对阈值 %g%%，每个组合最多复测 %d 次。进入复核的组合共 %d 个。[复核记录](%s)\n", ledger.Policy.MeanPercent, ledger.Policy.PairPercent, ledger.Policy.MaxRounds, len(ledger.Cases), archiveLink(measurement.RetestFile))
	if len(ledger.Cases) == 0 {
		return
	}
	fmt.Fprint(b, "\n| 测试 ID | 组合 | 阶段 | 状态 | 触发指标及原因 |\n|---:|---|---|---|---|\n")
	for _, c := range ledger.Cases {
		fmt.Fprintf(b, "| %d | %s | 初测 | 待复核 | %s |\n", c.ID, cell(c.Description), cell(measurement.DescribeDeviations(c.Initial)))
		for i, a := range c.Attempts {
			fmt.Fprintf(b, "| %d | %s | [复测 %d](%s) | %s | %s |\n", c.ID, cell(c.Description), i+1, archiveLink(a.Raw+"/"), a.State, cell(measurement.DescribeDeviations(a.Issues)))
		}
	}
}
