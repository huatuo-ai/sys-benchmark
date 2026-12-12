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
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

// MetricKey is independent of the human-readable label and output units.
type MetricKey struct {
	Program string `json:"program"`
	ID      string `json:"id"`
	Series  string `json:"series,omitempty"`
}

func (k MetricKey) String() string {
	if k.Program == "" && k.Series == "" {
		return k.ID
	}
	return k.Program + "\x1f" + k.ID + "\x1f" + k.Series
}

// ParseMetricKey decodes the internal comparable metric identity.
func ParseMetricKey(value string) MetricKey {
	parts := strings.Split(value, "\x1f")
	if len(parts) == 3 {
		return MetricKey{
			Program: parts[0],
			ID:      parts[1],
			Series:  parts[2],
		}
	}
	return MetricKey{ID: value}
}

type Metric struct {
	Key   MetricKey `json:"key"`
	Value float64   `json:"value"`
}

// Metrics uses comparable IDs internally and structured identities on disk.
// The archive representation always uses structured identities.
type Metrics map[string]float64

func (m Metrics) MarshalJSON() ([]byte, error) {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	values := make([]Metric, 0, len(names))
	for _, name := range names {
		values = append(values, Metric{
			Key:   ParseMetricKey(name),
			Value: m[name],
		})
	}
	return json.Marshal(values)
}

func (m *Metrics) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("null")) {
		*m = nil
		return nil
	}
	var values []Metric
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	decoded := make(Metrics, len(values))
	for _, item := range values {
		if item.Key.ID == "" || strings.Contains(item.Key.Program, "\x1f") || strings.Contains(item.Key.ID, "\x1f") || strings.Contains(item.Key.Series, "\x1f") {
			return fmt.Errorf("invalid metric identity")
		}
		key := item.Key.String()
		if _, exists := decoded[key]; exists {
			return fmt.Errorf("duplicate metric %q", key)
		}
		decoded[key] = item.Value
	}
	*m = decoded
	return nil
}

type Definition struct {
	Key        MetricKey `json:"key"`
	RawName    string    `json:"raw_name"`
	Selector   string    `json:"selector"`
	Label      string    `json:"label"`
	Unit       string    `json:"unit"`
	Meaning    string    `json:"meaning"`
	Direction  string    `json:"direction"`
	Required   bool      `json:"required,omitempty"`
	Diagnostic bool      `json:"diagnostic,omitempty"`
}

type Dimension struct {
	Key     string `json:"key"`
	Program string `json:"program"`
	Option  string `json:"option"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
}

// Description freezes format semantics and default views without executable code.
type Description struct {
	Version     int                `json:"version"`
	Layout      string             `json:"layout"`
	Title       string             `json:"title"`
	Legend      string             `json:"legend,omitempty"`
	Baseline    string             `json:"baseline"`
	Candidate   string             `json:"candidate"`
	Definitions []Definition       `json:"definitions"`
	Dimensions  []Dimension        `json:"dimensions,omitempty"`
	Charts      config.ChartConfig `json:"charts"`
}

// Normalize converts one tool/resource result at the acquisition boundary.
func (d Description) Normalize(raw map[string]float64, diagnostic bool) (Metrics, error) {
	values := make(Metrics, len(raw))
	consumed := make(map[string]bool, len(raw))
	for _, definition := range d.Definitions {
		if definition.Diagnostic != diagnostic {
			continue
		}
		value, exists := raw[definition.RawName]
		if !exists {
			if definition.Required && (definition.Key.Series == "" || d.rawSeriesPresent(raw, definition.Key.Program, definition.Key.Series)) {
				return nil, fmt.Errorf("missing required metric %s", definition.RawName)
			}
			continue
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("non-finite metric %s", definition.RawName)
		}
		key := definition.Key.String()
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate metric definition %q", key)
		}
		values[key] = value
		consumed[definition.RawName] = true
	}
	for name := range raw {
		if !consumed[name] {
			return nil, fmt.Errorf("undeclared metric %q", name)
		}
	}
	return values, nil
}

// Validate checks descriptors read across an archive boundary.
func (d Description) Validate() error {
	if d.Version != 1 || d.Title == "" || len(d.Definitions) == 0 {
		return fmt.Errorf("unsupported or incomplete format description")
	}
	if d.Layout != "fio" && d.Layout != "application" {
		return fmt.Errorf("unknown format layout %q", d.Layout)
	}
	keys := make(map[string]bool)
	for _, definition := range d.Definitions {
		key := definition.Key.String()
		if definition.Key.ID == "" || definition.RawName == "" || definition.Label == "" || definition.Unit == "" || definition.Meaning == "" || definition.Selector == "" || keys[key] {
			return fmt.Errorf("invalid or duplicate metric definition %q", key)
		}
		if definition.Direction != "higher" && definition.Direction != "lower" {
			return fmt.Errorf("unknown metric direction %q", definition.Direction)
		}
		keys[key] = true
	}
	axes := make(map[string]bool)
	for _, axis := range d.Dimensions {
		if axis.Key == "" || axis.Program == "" || axis.Option == "" || axis.Label == "" || axes[axis.Key] {
			return fmt.Errorf("invalid or duplicate dimension %q", axis.Key)
		}
		if axis.Kind != "category" && axis.Kind != "count" && axis.Kind != "bytes" {
			return fmt.Errorf("unknown dimension kind %q", axis.Kind)
		}
		axes[axis.Key] = true
	}
	return nil
}

// ValidateMetrics rejects incompatible identities at the persisted data boundary.
func (d Description) ValidateMetrics(values Metrics, diagnostic, required bool) error {
	definitions := make(map[string]Definition)
	for _, definition := range d.Definitions {
		if definition.Diagnostic != diagnostic {
			continue
		}
		key := definition.Key.String()
		definitions[key] = definition
		if _, ok := values[key]; required && definition.Required && !ok && (definition.Key.Series == "" || SeriesPresent(values, definition.Key.Program, definition.Key.Series)) {
			return fmt.Errorf("missing required metric %q", key)
		}
	}
	for key, value := range values {
		if _, ok := definitions[key]; !ok {
			return fmt.Errorf("undeclared archived metric %q", key)
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("non-finite archived metric %q", key)
		}
	}
	return nil
}

type Absence struct {
	Key    MetricKey `json:"key"`
	Reason string    `json:"reason"`
}

// SeriesPresent distinguishes an inactive result group from a missing metric.
func SeriesPresent(values Metrics, program, series string) bool {
	for name := range values {
		key := ParseMetricKey(name)
		if key.Program == program && key.Series == series {
			return true
		}
	}
	return false
}

func (d Description) rawSeriesPresent(values map[string]float64, program, series string) bool {
	for _, definition := range d.Definitions {
		if definition.Key.Program != program || definition.Key.Series != series {
			continue
		}
		if _, exists := values[definition.RawName]; exists {
			return true
		}
	}
	return false
}
