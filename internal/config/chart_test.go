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

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChartConfigFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charts.yaml")
	for _, input := range []string{
		"{}",
		"charts: null",
		"charts: []\nexplicit: true",
		"charts: []\n---\ncharts: []",
		"charts: [{x: jobs, metric: [p99]}]",
		"charts: [{x: jobs, metrics: []}]",
		"charts: [{metrics: [p99]}]",
		"charts: [{x: jobs, metrics: [p99], layout: merged}]",
	} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCharts(path); err == nil {
			t.Errorf("accepted invalid user configuration %q", input)
		}
	}

	input := "explicit: true\ncharts: [{x: jobs, metrics: [p99], filter: {queue_depth: 16}}]"
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := LoadChartSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	spec := snapshot.Charts[0]
	if !snapshot.UserSpecified || spec.Layout != LayoutPanels || spec.Filter["queue_depth"] != "16" {
		t.Fatalf("incorrect archived configuration: %+v", snapshot)
	}

	if err := os.WriteFile(path, []byte("charts: []"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCharts(path)
	if err != nil || len(c.Charts) != 0 {
		t.Fatalf("explicit table-only configuration: %v, %v", c, err)
	}
}
