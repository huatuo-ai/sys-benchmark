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
	"slices"
	"strconv"

	"github.com/huatuo-ai/sys-benchmark/internal/chart/yaxis"
	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

type dimensionKind uint8

const (
	dimensionUnknown dimensionKind = iota
	dimensionCategory
	dimensionCount
	dimensionBytes
)

type dimension struct {
	key   string
	label string
	kind  dimensionKind
}

type dimensionValue struct {
	label  string
	number *uint64
}

func (d dimension) parse(raw string) (dimensionValue, error) {
	v := dimensionValue{label: raw}
	if raw == "" {
		return v, fmt.Errorf("empty %s", d.key)
	}

	switch d.kind {
	case dimensionCategory:
		return v, nil
	case dimensionCount:
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || n == 0 {
			return v, fmt.Errorf("invalid %s %q", d.key, raw)
		}
		v.number = &n
	case dimensionBytes:
		n, err := config.ParseBlockBytes(raw)
		if err != nil {
			return v, err
		}
		v.number = &n
		v.label = formatBlockBytes(n)
	default:
		return v, fmt.Errorf("unknown dimension %q", d.key)
	}

	return v, nil
}

func formatBlockBytes(n uint64) string {
	for _, unit := range []string{"B", "KiB", "MiB"} {
		if n%1024 != 0 {
			return strconv.FormatUint(n, 10) + " " + unit
		}
		n /= 1024
	}

	return strconv.FormatUint(n, 10) + " GiB"
}

func (v dimensionValue) canonical() string {
	if v.number != nil {
		return strconv.FormatUint(*v.number, 10)
	}
	return v.label
}

type metric struct {
	selector    string
	archiveName string
	label       string
	unit        string
	direction   string
}

func (m metric) axisPolicy() yaxis.Policy {
	resolution := 0.01
	switch m.unit {
	case "IOPS":
		resolution = 1
	case "ms", "cores":
		resolution = 0.001
	}
	return yaxis.Policy{
		Resolution:  resolution,
		NonNegative: true,
		AllowLog:    m.selector == "p99",
	}
}

type chartRules struct {
	figureTitle    string
	legendNote     string
	dimensions     []dimension
	metrics        []metric
	defaults       config.ChartConfig
	baselineLabel  string
	candidateLabel string
}

func rulesForDescription(description measurement.Description) chartRules {
	rules := chartRules{
		figureTitle:    description.Title,
		legendNote:     description.Legend,
		defaults:       description.Charts,
		baselineLabel:  description.Baseline,
		candidateLabel: description.Candidate,
	}
	for _, axis := range description.Dimensions {
		kind := dimensionCategory
		switch axis.Kind {
		case "count":
			kind = dimensionCount
		case "bytes":
			kind = dimensionBytes
		}
		rules.dimensions = append(rules.dimensions, dimension{
			key:   axis.Key,
			label: axis.Label,
			kind:  kind,
		})
	}
	for _, definition := range description.Definitions {
		if definition.Diagnostic {
			continue
		}
		rules.metrics = append(rules.metrics, metric{
			selector:    definition.Selector,
			archiveName: definition.Key.String(),
			label:       definition.Label,
			unit:        definition.Unit,
			direction:   definition.Key.Series,
		})
	}
	return rules
}

// ResolveCharts validates a selection against the frozen tool format.
func ResolveCharts(plan *config.Plan, requested *config.ChartConfig, description measurement.Description) (config.ChartConfigSnapshot, error) {
	if err := description.Validate(); err != nil {
		return config.ChartConfigSnapshot{}, err
	}
	rules := rulesForDescription(description)

	if requested == nil {
		return config.ChartConfigSnapshot{ChartConfig: rules.defaults}, nil
	}

	snapshot := config.ChartConfigSnapshot{
		ChartConfig:   config.ChartConfig{Charts: slices.Clone(requested.Charts)},
		UserSpecified: true,
	}
	for i := range snapshot.Charts {
		spec := &snapshot.Charts[i]
		if spec.XAxis != "round" && !slices.ContainsFunc(rules.dimensions, func(d dimension) bool {
			return d.key == spec.XAxis && d.kind != dimensionCategory
		}) {
			return snapshot, fmt.Errorf("unknown chart x %q for %s", spec.XAxis, plan.Name)
		}

		spec.Metrics = slices.Clone(spec.Metrics)
		for j, selector := range spec.Metrics {
			if slices.Contains(spec.Metrics[:j], selector) || !slices.ContainsFunc(rules.metrics, func(m metric) bool { return m.selector == selector }) {
				return snapshot, fmt.Errorf("unknown or duplicate metric %q for %s", selector, plan.Name)
			}
		}

		spec.Filter = maps.Clone(spec.Filter)
		for _, key := range keys(spec.Filter) {
			index := slices.IndexFunc(rules.dimensions, func(d dimension) bool { return d.key == key })
			if index < 0 {
				return snapshot, fmt.Errorf("unknown chart filter %q for %s", key, plan.Name)
			}

			v, err := rules.dimensions[index].parse(spec.Filter[key])
			if err != nil {
				return snapshot, err
			}
			spec.Filter[key] = v.canonical()
		}
	}

	return snapshot, nil
}
