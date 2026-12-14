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

package measurement

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DecodeSample accepts name-keyed metrics only for journals identified as legacy.
func DecodeSample(data []byte, m *Manifest, legacy bool, s *Sample) error {
	if !legacy {
		return json.Unmarshal(data, s)
	}
	type sampleFields Sample
	var old struct {
		sampleFields
		Metrics     map[string]float64 `json:"metrics"`
		Diagnostics map[string]float64 `json:"diagnostics"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return err
	}
	*s = Sample(old.sampleFields)
	s.Case = legacyCase(s.Case, m)
	var err error
	s.Metrics, err = legacyMetrics(old.Metrics, m.Description, false)
	if err != nil {
		return err
	}
	s.Diagnostics, err = legacyMetrics(old.Diagnostics, m.Description, true)
	return err
}

func legacyCase(id int, m *Manifest) int {
	if id == 0 && len(m.Plan.Cases) == 0 && len(m.Plan.Combinations) == 0 {
		return 1
	}
	return id
}

func legacyMetrics(raw map[string]float64, d *Description, diagnostic bool) (Metrics, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	values := make(Metrics, len(raw))
	for _, def := range d.Definitions {
		if v, ok := raw[def.RawName]; ok && def.Diagnostic == diagnostic {
			values[def.Key.String()] = v
		}
	}
	if len(values) != len(raw) {
		return nil, fmt.Errorf("undeclared legacy metrics in %v", raw)
	}
	return values, nil
}

// ReadSummary also accepts a current result from a resumed legacy run.
func ReadSummary(dir string, m *Manifest, s *Summary) error {
	path := filepath.Join(dir, "result.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var header struct {
		Schema int    `json:"schema_version"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if header.ID != m.ID {
		return fmt.Errorf("mismatched summary ID %q", header.ID)
	}
	if header.Schema == SchemaVersion {
		return json.Unmarshal(data, s)
	}
	if header.Schema == 0 || header.Schema != m.InitialSchema {
		return fmt.Errorf("incompatible result schema %d", header.Schema)
	}
	type summaryFields Summary
	type differenceFields Difference
	var old struct {
		summaryFields
		Samples     []json.RawMessage  `json:"samples"`
		Differences []differenceFields `json:"differences"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return err
	}
	*s = Summary(old.summaryFields)
	s.Schema = SchemaVersion
	for _, raw := range old.Samples {
		var sample Sample
		if err := DecodeSample(raw, m, true, &sample); err != nil {
			return err
		}
		s.Samples = append(s.Samples, sample)
	}
	keys := make(map[string]string)
	for _, def := range m.Description.Definitions {
		if !def.Diagnostic {
			keys[def.RawName] = def.Key.String()
		}
	}
	for _, d := range old.Differences {
		key, ok := keys[d.Metric]
		if !ok {
			return fmt.Errorf("undeclared legacy paired metric %q", d.Metric)
		}
		d.Metric = key
		d.Case = legacyCase(d.Case, m)
		s.Differences = append(s.Differences, Difference(d))
	}
	return nil
}

// Older archives stored display text directly in status and retest records.
var archivedPhases = map[string]string{
	"启动":              "starting",
	"环境预检":            "preflight",
	"组别预检":            "group preflight",
	"资源清理":            "cleanup",
	"完成":              "done",
	"仍有待复核组合":         "retests pending",
	"清理或报告归档":         "cleanup or report export",
	"覆写并同步 fio 目标文件":  "rewrite and sync fio files",
	"等待 iotracing 就绪": "waiting for iotracing",
	"等待统一 fio 启动时间":   "waiting for fio start",
	"fio 预热":          "fio warmup",
	"fio 正式采样":        "fio measurement",
	"业务准备":            "workload setup",
	"业务预热":            "workload warmup",
	"等待采样就绪":          "waiting for sampler",
	"正式测量":            "measurement",
	"等待 bamai 就绪":     "waiting for bamai",
	"Redis 数据准备":      "Redis setup",
	"Redis 预热":        "Redis warmup",
	"Redis 正式采样":      "Redis measurement",
}

func PhaseLabel(phase string) string {
	if attempt, ok := strings.CutPrefix(phase, "复核 "); ok {
		if number, stage, ok := strings.Cut(attempt, " · "); ok {
			return "retest " + number + " / " + PhaseLabel(stage)
		}
	}
	if label, ok := archivedPhases[phase]; ok {
		return label
	}
	return phase
}

func CaseLabel(description string) string {
	if description == "固定参数" {
		return "fixed parameters"
	}
	return description
}

var archivedDiagnostics = []struct {
	pattern *regexp.Regexp
	format  string
}{
	{regexp.MustCompile(`^组合 ([0-9]+) 复测次数耗尽（([0-9]+/[0-9]+)），详见 (.+)$`), "case $1: retest limit reached ($2), see $3"},
	{regexp.MustCompile(`^组合 ([0-9]+) 复测次数耗尽$`), "case $1: retest limit reached"},
	{regexp.MustCompile(`^复核组合 ([0-9]+) 当前环境不可用: CPU 数不足（需要 ([0-9]+)，可用 ([0-9]+)）$`), "cannot retest case $1: insufficient CPUs (need $2, have $3)"},
	{regexp.MustCompile(`^复核组合 ([0-9]+) 当前环境不可用: (.*)$`), "cannot retest case $1: $2"},
	{regexp.MustCompile(`^复核组合 ([0-9]+): (.*)$`), "retest case $1: $2"},
	{regexp.MustCompile(`^CPU 数不足（需要 ([0-9]+)，可用 ([0-9]+)）$`), "insufficient CPUs (need $1, have $2)"},
	{regexp.MustCompile(`^复测中断，有效配对 ([0-9]+/[0-9]+)$`), "retest interrupted with $1 valid pairs"},
	{regexp.MustCompile(`^有效配对 ([0-9]+/[0-9]+)$`), "valid pairs $1"},
}

func DiagnosticLabel(message string) string {
	if message == "" {
		return ""
	}
	lines := strings.Split(message, "\n")
	for i, line := range lines {
		switch {
		case line == "缺少业务指标":
			lines[i] = "missing workload metrics"
		case strings.HasPrefix(line, "采样日志不完整: "):
			lines[i] = "incomplete sample journal: " + strings.TrimPrefix(line, "采样日志不完整: ")
		case strings.HasPrefix(line, "执行进程在「"):
			if phase, detail, ok := strings.Cut(strings.TrimPrefix(line, "执行进程在「"), "」阶段中断"); ok {
				lines[i] = strings.TrimSpace("worker interrupted during " + PhaseLabel(phase) + " " + DiagnosticLabel(strings.TrimSpace(detail)))
			}
		default:
			for _, format := range archivedDiagnostics {
				if format.pattern.MatchString(line) {
					lines[i] = format.pattern.ReplaceAllString(line, format.format)
					break
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}
