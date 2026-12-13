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
	"encoding/xml"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/huatuo-ai/sys-benchmark/internal/chart/yaxis"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
)

func chartsFor(t *testing.T, plan config.Plan, differences []measurement.Difference, specs ...config.ChartSpec) ([]chart, []string) {
	t.Helper()
	description := chartDescription(plan)
	differences = append([]measurement.Difference(nil), differences...)
	for i := range differences {
		if differences[i].Case == 0 {
			differences[i].Case = 1
		}
		for _, definition := range description.Definitions {
			if differences[i].Metric == definition.RawName {
				differences[i].Metric = definition.Key.String()
				break
			}
		}
	}

	var requested *config.ChartConfig
	if specs != nil {
		requested = &config.ChartConfig{Charts: specs}
	}

	snapshot, err := ResolveCharts(&plan, requested, description)
	if err != nil {
		t.Fatal(err)
	}

	data, err := buildRunComparison(&measurement.Manifest{Plan: plan, Description: &description}, &measurement.Summary{Differences: differences})
	if err != nil {
		t.Fatal(err)
	}

	rules := rulesForDescription(description)

	figures, notes, err := buildCharts(&rules, data, &snapshot)
	if err != nil {
		t.Fatal(err)
	}

	var charts []chart
	for _, figure := range figures {
		for _, view := range figure {
			charts = append(charts, view...)
		}
	}
	return charts, notes
}

func TestMatrixLatency(t *testing.T) {
	plan := config.Plan{
		Name:   "iotracing",
		Method: config.MethodFio,
		Rounds: 2,
	}
	var differences []measurement.Difference
	for i, block := range []string{"64k", "4096", "16k"} {
		plan.Cases = append(plan.Cases, config.IOCase{
			Mode:  "randrw",
			Block: block,
			Depth: 16,
			Jobs:  1,
		})
		for _, direction := range []string{"read", "write"} {
			for round := 1; round <= 2; round++ {
				if direction == "read" && block == "16k" {
					continue
				}

				base := float64(round * (i + 1))
				differences = append(differences, measurement.Difference{
					Case:      i + 1,
					Round:     round,
					Metric:    direction + " clat P99 ms",
					Baseline:  base,
					Candidate: base + 2,
				})
			}
		}
	}

	spec := config.ChartSpec{
		XAxis:   "block_size",
		Metrics: []string{"p99"},
	}
	pages, notes := chartsFor(t, plan, differences, spec)
	if len(notes) != 0 || len(pages) != 1 || len(pages[0].panels) != 2 {
		t.Fatalf("expected one page with read and write panels, got %v, notes %v", pages, notes)
	}

	page := pages[0]
	if page.yLabel != "P99 (ms)" {
		t.Fatalf("unexpected P99 axis label %q", page.yLabel)
	}
	read := page.panels[0]
	if !strings.Contains(read.title, "(read)") || !strings.Contains(page.panels[1].title, "(write)") {
		t.Fatalf("direction labels %q and %q", read.title, page.panels[1].title)
	}

	if page.xTicks[0].label != "4 KiB" || page.xTicks[0].position != 0 || page.xTicks[2].position != 2 || read.points[0].caseNumber != 2 ||
		read.points[0].baseline != 3 || read.points[0].candidate != 5 || read.points[0].validPairCount != 2 ||
		read.points[1].missingReason == "" || read.points[1].validPairCount != 0 || page.panels[1].points[1].validPairCount != 2 {
		t.Fatalf("unexpected ticks or paired means: %+v / %+v", page.xTicks, page.panels)
	}

	spec.Layout = config.LayoutSeparate
	separate, _ := chartsFor(t, plan, differences, spec)
	if len(separate) != 2 {
		t.Fatalf("expected two separate figures, got %d", len(separate))
	}
	for i := range separate {
		if !reflect.DeepEqual(separate[i].panels[0], page.panels[i]) || !reflect.DeepEqual(separate[i].xTicks, page.xTicks) {
			t.Fatalf("layout changed panel %d or its scale", i)
		}
	}

	var svg bytes.Buffer
	if err := writeSVG(&svg, "<P99 & ms>", "", chartFigure{{page}}); err != nil {
		t.Fatal(err)
	}

	dec := xml.NewDecoder(&svg)
	var paths []string
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}

		element, ok := token.(xml.StartElement)
		if !ok || element.Name.Local != "path" {
			continue
		}
		for _, attr := range element.Attr {
			if attr.Name.Local == "d" && strings.HasSuffix(attr.Value, " ") {
				paths = append(paths, attr.Value)
			}
		}
	}
	if len(paths) != 4 || strings.Count(paths[0], "M") != 2 || strings.Contains(paths[1], "L") || strings.Count(paths[2], "L") != 2 {
		t.Fatalf("expected a break only in the read series, got %v", paths)
	}
}

func TestScrapeRounds(t *testing.T) {
	plan := config.Plan{
		Name:   "metrics.scrape",
		Method: config.MethodScrape,
		Rounds: 10,
	}
	spec := config.ChartSpec{
		XAxis:   "round",
		Metrics: []string{"throughput", "p99", "cpu", "rss"},
	}
	var differences []measurement.Difference
	for _, metric := range []string{"Redis ops/s", "Redis P99 ms", "bamai CPU cores", "bamai peak RSS MiB"} {
		for _, round := range []int{2, 8} {
			differences = append(differences, measurement.Difference{
				Metric:    metric,
				Round:     round,
				Candidate: float64(round),
			})
		}
	}

	defaults, _ := chartsFor(t, plan, differences)
	if len(defaults) != len(spec.Metrics) {
		t.Fatalf("unexpected default charts: %v", defaults)
	}

	pages, notes := chartsFor(t, plan, differences, spec)
	if len(pages) != 4 || len(notes) != 0 {
		t.Fatalf("got %d figures and %v notes", len(pages), notes)
	}
	for i, page := range pages {
		unit := []string{"ops/s", "ms", "cores", "MiB"}[i]
		if page.unit != unit || strings.Contains(page.yLabel, "mean") || page.xTicks[len(page.xTicks)-1].position != 10 {
			t.Fatalf("incorrect units or rounds: %+v", page)
		}

		var valid int
		for j, tick := range page.xTicks {
			point := page.panels[0].points[j]
			if tick.position == 2 || tick.position == 8 {
				valid++
				if point.validPairCount != 1 || point.candidate != float64(tick.position) || point.baseline != 0 {
					t.Fatalf("round %d: %+v", tick.position, point)
				}
			} else if point.validPairCount != 0 || point.missingReason == "" {
				t.Fatalf("missing round %d: %+v", tick.position, point)
			}
		}
		if valid != 2 {
			t.Fatalf("expected both measured rounds, got %d", valid)
		}
	}
}

func TestChartFiltersAndAxes(t *testing.T) {
	plan := config.Plan{
		Name:   "iotracing",
		Method: config.MethodFio,
		Rounds: 1,
	}
	var differences []measurement.Difference
	for _, block := range []string{"4096", "32k"} {
		for _, jobs := range []int{1, 4} {
			for _, depth := range []int{2, 8} {
				plan.Cases = append(plan.Cases, config.IOCase{
					Mode:  "read",
					Block: block,
					Depth: depth,
					Jobs:  jobs,
				})
				differences = append(differences, measurement.Difference{
					Case:   len(plan.Cases),
					Round:  1,
					Metric: "read IOPS",
				})
			}
		}
	}

	for _, axis := range []string{"jobs", "queue_depth"} {
		spec := config.ChartSpec{
			XAxis:   axis,
			Metrics: []string{"iops"},
			Filter:  map[string]string{"block_size": "4k"},
		}
		charts, _ := chartsFor(t, plan, differences, spec)
		if len(charts) != 1 || len(charts[0].panels) != 2 || spec.Filter["block_size"] != "4k" {
			t.Fatalf("filter, all-zero scale or panel count for %s: %+v", axis, charts)
		}
		for _, panel := range charts[0].panels {
			if panel.scale.Ticks[yaxis.Intervals].Value <= panel.scale.Ticks[0].Value {
				t.Fatalf("degenerate all-zero scale: %+v", panel.scale)
			}
			for _, point := range panel.points {
				if point.validPairCount != 1 || point.caseNumber > 4 {
					t.Fatalf("unexpected case after filtering %s: %+v", axis, point)
				}
			}
		}
		spec.Filter["block_size"] = "1g"
		empty, notes := chartsFor(t, plan, differences, spec)
		if len(empty) != 0 || len(notes) == 0 {
			t.Fatalf("no explanation for empty filter on %s: %v", axis, notes)
		}
	}
}

func TestArchivedPairIdentity(t *testing.T) {
	description := chartDescription(config.Plan{Method: config.MethodFio})
	m := measurement.Manifest{Description: &description, Plan: config.Plan{
		Name:   "iotracing",
		Method: config.MethodFio,
		Cases:  []config.IOCase{{Mode: "read"}},
		Rounds: 1,
	}}
	valid := measurement.Difference{
		Case:   1,
		Round:  1,
		Metric: "read IOPS",
	}
	for i, differences := range [][]measurement.Difference{
		{valid, valid},
		{{
			Case:  0,
			Round: 1,
		}},
		{{
			Case:  2,
			Round: 1,
		}},
		{{
			Case:  1,
			Round: 2,
		}},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if _, err := buildRunComparison(&m, &measurement.Summary{Differences: differences}); err == nil {
				t.Fatal("invalid case/round accepted")
			}
		})
	}
}

func TestWorkloadRows(t *testing.T) {
	plan := config.Plan{
		Name:   "iotracing",
		Method: config.MethodFio,
		Rounds: 1,
	}
	var differences []measurement.Difference
	for jobs := 1; jobs <= 5; jobs++ {
		for _, block := range []string{"4k", "1m"} {
			plan.Cases = append(plan.Cases, config.IOCase{
				Mode:  "read",
				Block: block,
				Depth: 1,
				Jobs:  jobs,
			})
			differences = append(differences, measurement.Difference{
				Case:      len(plan.Cases),
				Round:     1,
				Metric:    "read MiB/s",
				Candidate: float64(jobs),
			})
		}
	}
	spec := config.ChartSpec{
		XAxis:   "block_size",
		Metrics: []string{"throughput"},
	}
	pages, _ := chartsFor(t, plan, differences, spec)
	if len(pages) != 1 || len(pages[0].panels) != 5 {
		t.Fatalf("expected five workload rows, got %+v", pages)
	}
	last := pages[0].panels[4]
	if last.scale.Ticks[yaxis.Intervals].Value != 8 || last.points[0].caseNumber != 9 {
		t.Fatalf("incorrect scale or case order: %+v", pages)
	}
}

func TestFormatChartSelection(t *testing.T) {
	plan := config.Plan{Name: "metrics.scrape", Method: config.MethodScrape}
	for _, spec := range []config.ChartSpec{
		{
			XAxis:   "jobs",
			Metrics: []string{"p99"},
		},
		{
			XAxis:   "round",
			Metrics: []string{"iops"},
		},
		{
			XAxis:   "round",
			Metrics: []string{"p99", "p99"},
		},
		{
			XAxis:   "round",
			Metrics: []string{"rss"},
			Filter:  map[string]string{"mode": "read"},
		},
	} {
		if _, err := ResolveCharts(&plan, &config.ChartConfig{Charts: []config.ChartSpec{spec}}, chartDescription(plan)); err == nil {
			t.Errorf("accepted an invalid scrape chart: %+v", spec)
		}
	}
}

// chartDescription adapts the existing cases to the current frozen-format API.
func chartDescription(plan config.Plan) measurement.Description {
	if plan.Method == config.MethodFio {
		plan.Programs = []config.Program{{Name: "fio", Load: config.LoadGenerator}}
		plan.Tools = map[string]config.ToolIdentity{"fio": {Kind: config.ToolFio}}
	} else {
		plan.Method = config.MethodScrape
		plan.Programs = []config.Program{{Name: "memtier", Load: config.LoadGenerator}, {Name: "bamai", Load: config.LoadServer}}
		plan.Tools = map[string]config.ToolIdentity{"memtier": {Kind: config.ToolMemtier}, "bamai": {Kind: config.ToolBamai}}
	}
	return tool.Describe(plan)
}
