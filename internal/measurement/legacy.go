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
