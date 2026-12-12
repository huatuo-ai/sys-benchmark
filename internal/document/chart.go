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
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

type axisTick struct {
	position uint64
	label    string
}

type pairedPoint struct {
	caseNumber     int
	validPairCount int
	baseline       float64
	candidate      float64
	missingReason  string
}

type chartPanel struct {
	key    string
	title  string
	points []pairedPoint
}

// Logarithmic ticks are powers of ten in the metric's original unit.
type logScale struct {
	minExponent int
	maxExponent int
}

type chart struct {
	pointsOnly     bool
	title          string
	xLabel         string
	yLabel         string
	unit           string
	baselineLabel  string
	candidateLabel string
	xTicks         []axisTick
	yMin           float64
	yMax           float64
	logScale       *logScale
	panels         []chartPanel
}

type panelGroup struct {
	key        string
	title      string
	points     map[uint64]pairedPoint
	validTicks int
}

func matchesFilter(row *caseComparison, filter map[string]string) bool {
	for key, expected := range filter {
		value, ok := row.conditions[key]
		if !ok || value.canonical() != expected {
			return false
		}
	}

	return true
}

func metricAxis(m metric) string {
	if m.label == m.unit {
		return m.label
	}

	return m.label + " (" + m.unit + ")"
}

// For a round series keep a break on either side of a missing interval without
// allocating positions for every round of a partially completed plan.
func addRoundPoints(group *panelGroup, ticks map[uint64]string, pairs *metricPairs, caseNumber, rounds int) {
	for round, d := range pairs.ByRound {
		key := uint64(round)
		group.points[key] = pairedPoint{
			caseNumber:     caseNumber,
			validPairCount: 1,
			baseline:       d.Baseline,
			candidate:      d.Candidate,
		}
		ticks[key] = strconv.Itoa(round)
		for _, neighbor := range []int{round - 1, round + 1} {
			if neighbor >= 1 && neighbor <= rounds && pairs.ByRound[neighbor] == nil {
				ticks[uint64(neighbor)] = strconv.Itoa(neighbor)
			}
		}
	}
	group.validTicks += len(pairs.ByRound)
	ticks[1] = "1"
	ticks[uint64(rounds)] = strconv.Itoa(rounds)
}

// Each metric has its own scale, shared by all its workload panels.
func planMetric(rules *chartRules, data *runComparison, spec config.ChartSpec, selector string) (*chart, []string, error) {
	round := spec.XAxis == "round"
	xLabel := "Round"
	for _, d := range rules.dimensions {
		if d.key == spec.XAxis {
			xLabel = d.label
		}
	}

	var groups []*panelGroup
	byKey := make(map[string]*panelGroup)
	ticks := make(map[uint64]string)
	observedTicks := make(map[uint64]bool)
	var notes []string
	var metricLabel, yLabel, unit string
	for i := range data.cases {
		row := &data.cases[i]
		if !matchesFilter(row, spec.Filter) {
			continue
		}

		for _, m := range rules.metrics {
			if m.selector != selector || !m.appliesTo(row) {
				continue
			}
			metricLabel, yLabel, unit = m.label, metricAxis(m), m.unit
			pairs := row.byArchiveMetric[m.archiveName]
			key, title := panelIdentity(row, rules.dimensions, spec.XAxis, m)
			if round {
				key += ":" + strconv.Itoa(row.caseNumber)
				caseLabel := fmt.Sprintf("Case %d", row.caseNumber)
				if title != "" {
					caseLabel += " / " + title
				}
				title = caseLabel
			}

			group := byKey[key]
			if group == nil {
				group = &panelGroup{
					key:    key,
					title:  title,
					points: make(map[uint64]pairedPoint),
				}
				byKey[key] = group
				groups = append(groups, group)
			}

			if round {
				if pairs != nil {
					addRoundPoints(group, ticks, pairs, row.caseNumber, data.plannedRounds)
				}
				continue
			}

			v := row.conditions[spec.XAxis]
			if v.number == nil {
				if m.direction == "" || pairs != nil {
					notes = append(notes, fmt.Sprintf("组合 %d 的 %s %q 无法定位为数值刻度", row.caseNumber, xLabel, v.label))
				}
				continue
			}
			n := *v.number
			if old, exists := group.points[n]; exists {
				return nil, nil, fmt.Errorf("cases %d and %d occupy the same %s tick %d for %s", old.caseNumber, row.caseNumber, spec.XAxis, n, m.archiveName)
			}

			point := pairedPoint{caseNumber: row.caseNumber}
			switch {
			case pairs != nil:
				point.baseline, point.candidate = pairs.Means()
				point.validPairCount = len(pairs.ByRound)
				observedTicks[n] = true
				group.validTicks++
			case row.skipReason != "":
				point.missingReason = "Case skipped (see measurement details)"
			default:
				point.missingReason = "No valid pair for this metric"
			}
			group.points[n] = point
			if _, exists := ticks[n]; !exists {
				ticks[n] = v.label
			}
		}
	}

	var panels []chartPanel
	var yMin, yMax float64
	measuredMin := math.Inf(1)
	values := slices.Sorted(maps.Keys(ticks))
	var maxTicks int
	for _, group := range groups {
		maxTicks = max(maxTicks, group.validTicks)
	}
	// A coupled matrix can have several measured workloads but no sweep
	// at fixed conditions. Preserve each observed pair without fitting a line.
	pointsOnly := !round && spec.Layout != config.LayoutSeparate && maxTicks == 1 && len(observedTicks) >= 2
	for _, group := range groups {
		if round && group.validTicks == 0 {
			notes = append(notes, fmt.Sprintf("%s，%s没有有效配对轮次。", group.title, yLabel))
			continue
		}
		if !round && (group.validTicks == 0 || group.validTicks == 1 && !pointsOnly) {
			notes = append(notes, fmt.Sprintf("%s，%s按%s仅有 %d 个有效档位，至少需要 2 个。", group.title, yLabel, xLabel, group.validTicks))
			continue
		}

		panel := chartPanel{
			key:    group.key,
			title:  group.title,
			points: make([]pairedPoint, len(values)),
		}
		for i, n := range values {
			point, ok := group.points[n]
			if !ok {
				point.missingReason = "Not scheduled"
				if round {
					point.missingReason = "No valid pair for this round"
				}
			}
			panel.points[i] = point
			if point.validPairCount > 0 {
				measuredMin = min(measuredMin, point.baseline, point.candidate)
			}
			yMin = min(yMin, point.baseline, point.candidate)
			yMax = max(yMax, point.baseline, point.candidate)
		}
		panels = append(panels, panel)
	}

	if len(panels) == 0 {
		if len(notes) == 0 {
			notes = append(notes, fmt.Sprintf("%s 按%s没有至少两个有效档位，请核对筛选条件、跳过原因和指标明细。", selector, xLabel))
		}
		return nil, notes, nil
	}
	if yMax == yMin {
		yMax = 1
	}

	c := chart{
		pointsOnly:     pointsOnly,
		title:          metricLabel,
		xLabel:         xLabel,
		yLabel:         yLabel,
		unit:           unit,
		baselineLabel:  rules.baselineLabel,
		candidateLabel: rules.candidateLabel,
		yMin:           yMin,
		yMax:           yMax,
		panels:         panels,
	}
	if selector == "p99" && measuredMin > 0 && measuredMin <= yMax/10 {
		// Leave room for the markers even when a measurement is an exact decade.
		c.logScale = &logScale{
			minExponent: int(math.Floor(math.Log10(measuredMin) - 0.25)),
			maxExponent: int(math.Ceil(math.Log10(yMax) + 0.25)),
		}
	}
	for i, n := range values {
		position := uint64(i)
		if round {
			position = n
		}
		c.xTicks = append(c.xTicks, axisTick{
			position: position,
			label:    ticks[n],
		})
	}
	return &c, notes, nil
}

// A view shares one horizontal axis. An overview stacks the configured views.
type chartView []chart
type chartFigure []chartView

func buildCharts(rules *chartRules, data *runComparison, snapshot *config.ChartConfigSnapshot) ([]chartFigure, []string, error) {
	var figures []chartFigure
	overview := -1
	var notes []string
	for _, spec := range snapshot.Charts {
		var columns chartView
		for _, selector := range spec.Metrics {
			metric, missing, err := planMetric(rules, data, spec, selector)
			if err != nil {
				return nil, nil, err
			}

			if snapshot.UserSpecified {
				notes = append(notes, missing...)
			}
			if metric == nil {
				continue
			}
			if spec.Layout == config.LayoutSeparate {
				for i := range metric.panels {
					single := *metric
					single.panels = metric.panels[i : i+1]
					figures = append(figures, chartFigure{{single}})
				}
			} else {
				columns = append(columns, *metric)
			}
		}
		if len(columns) > 0 {
			if overview < 0 {
				overview = len(figures)
				figures = append(figures, nil)
			}
			figures[overview] = append(figures[overview], columns)
		}
	}
	return figures, notes, nil
}
