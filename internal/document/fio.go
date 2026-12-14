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
	"slices"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func writeFioCacheNote(b *bytes.Buffer, m *measurement.Manifest) {
	if m.Plan.Method != config.MethodFio || m.Resources["fio_job_bytes"] == "" {
		return
	}
	directRead := slices.ContainsFunc(m.Commands, func(cmd measurement.Command) bool {
		if cmd.Load != config.LoadGenerator || cmd.Case < 1 || cmd.Case > len(m.Plan.Cases) {
			return false
		}
		direct, _ := config.Option(cmd.Argv, "--direct")
		return direct == "1" && m.Plan.Cases[cmd.Case-1].IncludesDirection("read")
	})
	if !directRead {
		return
	}
	readPath, medium := "设备控制器仍可能缓存数据", "存储介质"
	models := strings.ToUpper(m.Hardware["工作盘设备链"])
	if strings.Contains(models, "PERC") || strings.Contains(models, "MEGARAID") {
		readPath, medium = "仍会经过 RAID 控制器", "成员盘"
	}
	fmt.Fprint(b, "\n### 补充说明 · 磁盘缓存对读吞吐量的影响\n\n")
	fmt.Fprintf(b, "fio 使用 `direct=1` 时，读请求绕过 Linux 文件页缓存，%s。准备阶段的 `fsync` 要求此前写入的数据持久化。同步完成后，控制器仍可能保留刚写入的数据块。再次读取同一地址时，若缓存命中，控制器就能直接返回数据，省去等待%s读取的时间。\n", readPath, medium)
	fmt.Fprint(b, "\n在相同队列深度下，缓存命中较多的一组可能在同一测量窗口内完成更多读取。此时，两组的吞吐量差异也会受到缓存状态的影响。为使基线组和 iotracing 组的起始条件更接近，本测试在每个样本前覆写并同步待读范围，再从末次同步完成时起等待相同时间启动 fio。\n")
}

// Include unmeasured fio directions when the workload planned them, so that
// skipped cases and a missing latency percentile retain their place on the axis.
func (m metric) appliesTo(row *caseComparison) bool {
	if m.direction == "" || row.byArchiveMetric[m.archiveName] != nil {
		return true
	}

	if row.io.IncludesDirection(m.direction) {
		return true
	}
	return row.byArchiveMetric[row.ioMetrics[m.direction].iops] != nil
}

func ioConditions(c config.IOCase) map[string]dimensionValue {
	// A block size is independent of its numeric spelling in the native arguments.
	block, _ := (dimension{kind: dimensionBytes}).parse(c.Block)

	depth, jobs := uint64(c.Depth), uint64(c.Jobs)
	return map[string]dimensionValue{
		"mode":       {label: c.Mode},
		"block_size": block,
		"jobs": {
			label:  strconv.Itoa(c.Jobs),
			number: &jobs,
		},
		"queue_depth": {
			label:  strconv.Itoa(c.Depth),
			number: &depth,
		},
	}
}

func panelIdentity(row *caseComparison, dimensions []dimension, xAxis string, m metric) (string, string) {
	var parts, conditions []string
	var title string
	for _, d := range dimensions {
		if d.key == xAxis {
			continue
		}

		value := row.conditions[d.key]
		parts = append(parts, strconv.Quote(value.canonical()))
		switch d.key {
		case "mode":
			title = fioModeLabel(value.label)
		case "block_size":
			conditions = append(conditions, value.label)
		case "jobs":
			jobs := value.label + " Jobs"
			if value.label == "1" {
				jobs = "1 Job"
			}
			conditions = append(conditions, jobs)
		case "queue_depth":
			conditions = append(conditions, "QD "+value.label)
		default:
			conditions = append(conditions, d.label+" "+value.label)
		}
	}

	mode, _, _ := strings.Cut(row.io.Mode, ":")
	if m.direction != "" && m.direction != strings.TrimPrefix(mode, "rand") {
		title += " (" + m.direction + ")"
	}
	if len(conditions) > 0 {
		title += " (" + strings.Join(conditions, ", ") + ")"
	}

	return strings.Join(parts, "/") + ":" + m.direction, title
}

func fioModeLabel(mode string) string {
	switch mode {
	case "read":
		return "Sequential Read"
	case "write":
		return "Sequential Write"
	case "randread":
		return "Random Read"
	case "randwrite":
		return "Random Write"
	case "rw", "readwrite":
		return "Sequential Mixed I/O"
	case "randrw":
		return "Random Mixed I/O"
	}
	return mode
}
