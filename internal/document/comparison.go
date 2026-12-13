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
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

type metricPairs = measurement.PairAggregate

type ioMetricKeys struct{ throughput, iops, p99 string }

type caseComparison struct {
	rounds          int
	ioMetrics       map[string]ioMetricKeys
	caseNumber      int
	io              config.IOCase
	description     string
	conditions      map[string]dimensionValue
	skipReason      string
	byArchiveMetric map[string]*metricPairs
}

type runComparison struct {
	layout    string
	ioMetrics map[string]ioMetricKeys
	cases     []caseComparison
}

func buildRunComparison(m *measurement.Manifest, s *measurement.Summary) (*runComparison, error) {
	plan := m.Plan
	if m.Description == nil {
		return nil, fmt.Errorf("missing format description")
	}
	cases := plan.Cases

	data := &runComparison{
		layout:    m.Description.Layout,
		ioMetrics: make(map[string]ioMetricKeys),
		cases:     make([]caseComparison, max(1, len(cases), len(m.Plan.Combinations))),
	}
	if m.Description != nil {
		for _, definition := range m.Description.Definitions {
			if definition.Key.Series == "" {
				continue
			}
			values := data.ioMetrics[definition.Key.Series]
			switch definition.Selector {
			case "throughput":
				values.throughput = definition.Key.String()
			case "iops":
				values.iops = definition.Key.String()
			case "p99":
				values.p99 = definition.Key.String()
			}
			data.ioMetrics[definition.Key.Series] = values
		}
	}
	for i := range data.cases {
		row := &data.cases[i]
		row.ioMetrics = data.ioMetrics
		row.caseNumber = i + 1
		row.rounds = m.Plan.Rounds
		if n, ok := s.CaseRounds[i+1]; ok {
			if n < 1 {
				return nil, fmt.Errorf("invalid round count for case %d", i+1)
			}
			row.rounds = n
		}
		row.skipReason = m.Skipped[i+1]
		row.byArchiveMetric = make(map[string]*metricPairs)
		if i < len(m.Plan.Combinations) {
			row.description = m.Plan.Combinations[i].Description()
			row.conditions = make(map[string]dimensionValue)
		}

		if i < len(cases) {
			row.io = cases[i]
			row.conditions = ioConditions(cases[i])
		}
		if i < len(plan.Combinations) {
			row.conditions = make(map[string]dimensionValue)
			for _, axis := range m.Description.Dimensions {
				for _, program := range plan.Combinations[i].Programs {
					if program.Name != axis.Program {
						continue
					}
					value, ok := config.Option(program.Args, axis.Option)
					if !ok {
						continue
					}
					kind := dimensionCategory
					switch axis.Kind {
					case "count":
						kind = dimensionCount
					case "bytes":
						kind = dimensionBytes
					}
					parsed, err := (dimension{
						key:  axis.Key,
						kind: kind,
					}).parse(value)
					if err != nil {
						return nil, err
					}
					row.conditions[axis.Key] = parsed
				}
			}
		}

	}

	aggregated, err := measurement.Aggregate(s.Differences, max(len(m.Plan.Cases), len(m.Plan.Combinations)), m.Plan.Rounds, s.CaseRounds, m.Skipped)
	if err != nil {
		return nil, err
	}
	for number, metrics := range aggregated {
		data.cases[number-1].byArchiveMetric = metrics
	}

	return data, nil
}

func change(base, candidate float64) string {
	if base == 0 {
		return "基线为零"
	}
	_, percent := measurement.Change(base, candidate)
	return fmt.Sprintf("%+.2f%%", *percent)
}

func modeName(mode string) string {
	switch mode {
	case "randread":
		return "随机读"
	case "read":
		return "顺序读"
	case "randwrite":
		return "随机写"
	case "write":
		return "顺序写"
	}
	return mode
}

func blockLabel(s string) string {
	n, err := config.ParseBlockBytes(s)
	if err != nil {
		return s
	}

	return formatBlockBytes(n)
}

func ioLabels(mode, metric string) (string, string) {
	modeLabel := modeName(mode)
	direction, unit, ok := strings.Cut(metric, " ")
	name, known := map[string]string{"read": "读", "write": "写", "trim": "TRIM"}[direction]
	if !ok || !known {
		return modeLabel, metric
	}
	switch unit {
	case "IOPS", "MiB/s":
	case "clat P99 ms":
		unit = "P99（ms）"
	default:
		return modeLabel, metric
	}
	base, _, _ := strings.Cut(mode, ":")
	if strings.TrimPrefix(base, "rand") != direction {
		modeLabel += "（" + name + "）"
	}
	return modeLabel, unit
}

// Application reports compare the same workload on each side of a pair.
func applicationTable(b *bytes.Buffer, data *runComparison, rules *chartRules) {
	fmt.Fprint(b, "\n### 性能影响总表\n\n每行对应一个负载组合。各指标按有效配对计算相对基线的变化。\n\n| 组合 |")
	for _, metric := range rules.metrics {
		fmt.Fprintf(b, " %s |", cell(metricAxis(metric)))
	}
	fmt.Fprintln(b, "\n|---|"+strings.Repeat("---:|", len(rules.metrics)))
	for _, row := range data.cases {
		label := strconv.Itoa(row.caseNumber)
		if row.description != "" {
			label += " / " + row.description
		}
		fmt.Fprintf(b, "| %s |", cell(label))
		for _, metric := range rules.metrics {
			value := "未测"
			if pairs := row.byArchiveMetric[metric.archiveName]; pairs != nil {
				value = change(pairs.Means())
			} else if row.skipReason != "" {
				value = "跳过"
			}
			fmt.Fprintf(b, " %s |", value)
		}
		fmt.Fprintln(b)
	}
}

// pairedChanges screens the two counterbalanced relative changes without
// discarding either measurement. A positive change has the raw metric's sign.
func pairedChanges(pairs *metricPairs, threshold float64) string {
	var changes [2]float64
	labels := [2]string{"—", "—"}
	var classes [2]int
	count := 0
	for i := range changes {
		d := pairs.ByRound[i+1]
		if d == nil || d.Percent == nil {
			continue
		}
		changes[i] = *d.Percent
		labels[i] = fmt.Sprintf("%+.2f%%", changes[i])
		count++
		switch {
		case changes[i] >= threshold:
			classes[i] = 1
		case changes[i] <= -threshold:
			classes[i] = -1
		}
	}
	note := "阈值内"
	switch {
	case count < 2:
		note = "样本不足"
	case classes[0] != classes[1] && math.Abs(changes[0]-changes[1]) >= threshold:
		note = "跨轮不一致"
	case classes[0] == classes[1] && classes[0] != 0:
		note = "同向变化，待确认"
	case classes[0] != classes[1]:
		note = "阈值附近"
	}
	return strings.Join(labels[:], " / ") + " | " + note
}

func analysisTables(b *bytes.Buffer, m *measurement.Manifest, s *measurement.Summary, data *runComparison, rules *chartRules) {
	storage := data.layout == "fio"
	if storage {
		throughputTable(b, data)
	} else {
		applicationTable(b, data, rules)
	}
	fmt.Fprint(b, "\n### 实测明细\n\n")
	test := m.Plan.Name + "测试"
	prefix := ""
	divider := ""
	if !storage && len(data.cases) > 1 {
		prefix = " 组合 |"
		divider = "---|"
	}
	if storage {
		prefix = " 测试模式 | 队列深度 | 块大小 | jobs 数 |"
		divider = "---|---:|---|---:|"
	}
	paired := storage && m.Plan.Rounds == 2 && m.Resources["fio_job_bytes"] != ""
	classPercent := config.DefaultRetestPolicy().MeanPercent
	if s.Retest != nil {
		classPercent = s.Retest.Policy.MeanPercent
	}
	extra, extraDivider := "", ""
	if paired {
		extra = " 第一对 / 第二对相对差 | 判读 |"
		extraDivider = "---:|---|"
	}
	fmt.Fprintf(b, "|%s 有效配对 | 指标 | 基线测试 | %s | 影响变化 |%s\n|%s---:|---|---:|---:|---:|%s\n", prefix, test, extra, divider, extraDivider)
	for _, row := range data.cases {
		c := row.io
		writeRow := func(metric string, count int, values string) {
			fmt.Fprint(b, "|")
			if !storage && len(data.cases) > 1 {
				fmt.Fprintf(b, " %s |", cell(strconv.Itoa(row.caseNumber)+" / "+row.description))
			}
			if storage {
				if paired {
					detail := "— / — | 样本不足"
					if row.rounds != 2 {
						detail = "— | 见有效配对均值"
					} else if pairs := row.byArchiveMetric[metric]; pairs != nil {
						detail = pairedChanges(pairs, classPercent)
					}
					values += " | " + detail
				}
				var mode string
				display := metric
				if m.Description != nil {
					for _, definition := range m.Description.Definitions {
						if definition.Key.String() == metric {
							display = definition.RawName
							break
						}
					}
				}
				mode, metric = ioLabels(c.Mode, display)
				fmt.Fprintf(b, " %s | %d | %s | %d |", cell(mode), c.Depth, cell(row.conditions["block_size"].label), c.Jobs)
			}
			fmt.Fprintf(b, " %d/%d | %s | %s |\n", count, row.rounds, cell(metric), values)
		}
		for _, metric := range keys(row.byArchiveMetric) {
			v := row.byArchiveMetric[metric]
			base, candidate := v.Means()
			if !storage {
				for _, item := range rules.metrics {
					if item.archiveName == metric {
						metric = metricAxis(item)
						break
					}
				}
			}
			delta, _ := measurement.Change(base, candidate)
			values := fmt.Sprintf("%.4f | %.4f | %+.4f（%s）", base, candidate, delta, change(base, candidate))
			writeRow(metric, len(v.ByRound), values)
		}
		for _, d := range []string{"read", "write", "trim"} {
			if row.byArchiveMetric[data.ioMetrics[d].iops] != nil && row.byArchiveMetric[data.ioMetrics[d].p99] == nil {
				writeRow(d+" clat P99 ms", 0, "— | — | fio 未返回该方向的 P99")
			}
		}
		if len(row.byArchiveMetric) == 0 {
			note := row.skipReason
			if note == "" {
				note = "未获得有效配对"
			}
			writeRow(note, 0, "— | — | —")
		}
	}
	fmt.Fprint(b, "\n两组取同一批有效配对的算术平均。影响变化为测试均值减基线均值，括号内为相对基线均值的百分比。")
	if slices.ContainsFunc(rules.metrics, func(m metric) bool { return m.selector == "p99" }) {
		fmt.Fprint(b, "P99 为各轮正式窗口延迟 P99 的均值。")
	}
	fmt.Fprintln(b)
	if paired {
		fmt.Fprintf(b, "逐对相对差为（测试组－基线）/ 基线。吞吐与 IOPS 上升、P99 下降表示测试组表现更好。按 ±%g%% 分为上升、下降和阈值内。两对类别不同且相差至少 %g 个百分点时标为跨轮不一致。\n", classPercent, classPercent)
	}
	if storage {
		for _, sample := range s.Samples {
			if reason := strings.TrimSpace(sample.InvalidReason + " " + sample.Error); reason != "" {
				fmt.Fprintf(b, "\n- 组合 %d / 第 %d 对 / %s 无效，%s。\n", sample.Case, sample.Round, sample.Group, cell(reason))
			}
		}
	}
	if !storage {
		fmt.Fprint(b, "\n### 逐组观测\n\n| 组合 | 轮次 | 组别 | 实际观测 |\n|---:|---:|---|---|\n")
		for _, row := range s.Samples {
			fmt.Fprintf(b, "| %d | %d | %s | %s |\n", max(1, row.Case), row.Round, row.Group, cell(strings.TrimSpace(row.Evidence+" "+row.Error)))
		}
	}
}

func throughputTable(b *bytes.Buffer, data *runComparison) {
	type row struct {
		mode        string
		depth, jobs int
	}
	type blockResult struct {
		label    string
		measured bool
	}
	var modes, blocks []string
	cells := make(map[row]map[string]blockResult)
	for _, combo := range data.cases {
		c := combo.io
		r := row{
			mode:  c.Mode,
			depth: c.Depth,
			jobs:  c.Jobs,
		}
		if cells[r] == nil {
			if !slices.Contains(modes, r.mode) {
				modes = append(modes, r.mode)
			}
			cells[r] = make(map[string]blockResult)
		}
		block := combo.conditions["block_size"].label
		if !slices.Contains(blocks, block) {
			blocks = append(blocks, block)
		}
		label := "未测"
		var base, candidate float64
		measured := false
		for _, metric := range []string{data.ioMetrics["read"].throughput, data.ioMetrics["write"].throughput, data.ioMetrics["trim"].throughput} {
			if v := combo.byArchiveMetric[metric]; v != nil {
				base += v.BaselineSum
				candidate += v.CandidateSum
				measured = true
			}
		}
		switch {
		case measured:
			label = change(base, candidate)
		case combo.skipReason != "":
			label = "跳过（" + cell(combo.skipReason) + "）"
		}
		if other, exists := cells[r][block]; exists {
			label = "多组，见实测明细"
			measured = measured || other.measured
		}
		cells[r][block] = blockResult{
			label:    label,
			measured: measured,
		}
	}

	best := make(map[string]row)
	coverage := make(map[string]int)
	for r, results := range cells {
		var measured int
		for _, result := range results {
			if result.measured {
				measured++
			}
		}
		prev, ok := best[r.mode]
		rank := cmp.Or(
			cmp.Compare(measured, coverage[r.mode]),
			cmp.Compare(r.depth, prev.depth),
			cmp.Compare(r.jobs, prev.jobs),
		)
		if !ok || rank > 0 {
			best[r.mode] = r
			coverage[r.mode] = measured
		}
	}

	fmt.Fprint(b, "\n### 吞吐影响总表\n\n每种模式选取有吞吐实测值的块大小最多的一组。覆盖数相同时，优先选取每个 job 的队列深度较大、其次 jobs 数较大的一组。百分比为对比条件下相对于基线的吞吐变化。\n\n| 测试模式 | 每个 Job 的队列深度 | Job 数 |")
	for _, block := range blocks {
		fmt.Fprintf(b, " %s |", cell(block))
	}
	fmt.Fprint(b, "\n|---|---:|---:|"+strings.Repeat("---:|", len(blocks))+"\n")
	for _, mode := range modes {
		r := best[mode]
		fmt.Fprintf(b, "| %s | %d | %d |", cell(modeName(r.mode)), r.depth, r.jobs)
		for _, block := range blocks {
			label := "未计划"
			if v, ok := cells[r][block]; ok {
				label = v.label
			}
			fmt.Fprintf(b, " %s |", label)
		}
		fmt.Fprintln(b)
	}
}
