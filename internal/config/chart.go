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

package config

import "fmt"

type ChartLayout string

const (
	LayoutPanels   ChartLayout = "panels"
	LayoutSeparate ChartLayout = "separate"
)

type ChartSpec struct {
	XAxis   string            `yaml:"x" json:"x"`
	Metrics []string          `yaml:"metrics" json:"metrics"`
	Filter  map[string]string `yaml:"filter,omitempty" json:"filter,omitempty"`
	Layout  ChartLayout       `yaml:"layout,omitempty" json:"layout,omitempty"`
}

type ChartConfig struct {
	Charts []ChartSpec `yaml:"charts" json:"charts"`
}

type ChartConfigSnapshot struct {
	ChartConfig   `yaml:",inline"`
	UserSpecified bool `yaml:"explicit"`
}

func (c *ChartConfig) validate() error {
	if c.Charts == nil {
		return fmt.Errorf("expected a charts list")
	}

	for i := range c.Charts {
		spec := &c.Charts[i]
		if spec.XAxis == "" || len(spec.Metrics) == 0 {
			return fmt.Errorf("charts[%d] requires x and metrics", i)
		}

		switch spec.Layout {
		case "":
			spec.Layout = LayoutPanels
		case LayoutPanels, LayoutSeparate:
		default:
			return fmt.Errorf("charts[%d]: unknown layout %q", i, spec.Layout)
		}
	}

	return nil
}

func LoadCharts(path string) (*ChartConfig, error) {
	var c ChartConfig
	if err := decodeYAML(path, &c); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

func LoadChartSnapshot(path string) (*ChartConfigSnapshot, error) {
	var s ChartConfigSnapshot
	if err := decodeYAML(path, &s); err != nil {
		return nil, err
	}
	if err := s.ChartConfig.validate(); err != nil {
		return nil, err
	}

	return &s, nil
}
