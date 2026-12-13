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
	"slices"
)

type Difference struct {
	Case      int      `json:"case,omitempty"`
	Round     int      `json:"round"`
	Metric    string   `json:"metric"`
	Baseline  float64  `json:"baseline"`
	Candidate float64  `json:"candidate"`
	Delta     float64  `json:"delta"`
	Percent   *float64 `json:"percent,omitempty"`
}

// Compare requires both sides to contain the same measured directions and units.
func Compare(a, b Sample, description *Description) ([]Difference, error) {
	if a.Group == "candidate" {
		a, b = b, a
	}
	if a.Group != "baseline" || b.Group != "candidate" || a.Case != b.Case || a.Round != b.Round || a.Error != "" || b.Error != "" || a.InvalidReason != "" || b.InvalidReason != "" {
		return nil, fmt.Errorf("incomplete pair in round %d", a.Round)
	}
	if description == nil || len(a.Metrics) == 0 || len(b.Metrics) == 0 {
		return nil, fmt.Errorf("pair requires format description and metrics")
	}
	var keys []string
	for _, definition := range description.Definitions {
		if definition.Diagnostic {
			continue
		}
		key := definition.Key.String()
		_, left := a.Metrics[key]
		_, right := b.Metrics[key]
		if definition.Required && (!left || !right) && (definition.Key.Series == "" || SeriesPresent(a.Metrics, definition.Key.Program, definition.Key.Series) || SeriesPresent(b.Metrics, definition.Key.Program, definition.Key.Series)) {
			return nil, fmt.Errorf("missing required paired metric %s in round %d", key, a.Round)
		}
		if left && right {
			keys = append(keys, key)
		}
	}

	if len(keys) == 0 {
		return nil, fmt.Errorf("no comparable metrics in round %d", a.Round)
	}
	slices.Sort(keys)
	var differences []Difference
	for _, k := range keys {
		base := a.Metrics[k]
		candidate, ok := b.Metrics[k]
		if !ok {
			return nil, fmt.Errorf("candidate missing %s in round %d", k, a.Round)
		}
		if math.IsNaN(base) || math.IsInf(base, 0) || math.IsNaN(candidate) || math.IsInf(candidate, 0) {
			return nil, fmt.Errorf("non-finite metric %s", k)
		}
		diff := Difference{
			Case:      a.Case,
			Round:     a.Round,
			Metric:    k,
			Baseline:  base,
			Candidate: candidate,
		}
		diff.Delta, diff.Percent = Change(base, candidate)

		differences = append(differences, diff)
	}
	return differences, nil
}

func (d Difference) MarshalJSON() ([]byte, error) {
	type differenceJSON Difference
	return json.Marshal(struct {
		differenceJSON
		Metric MetricKey `json:"metric"`
	}{
		differenceJSON: differenceJSON(d),
		Metric:         ParseMetricKey(d.Metric),
	})
}

func (d *Difference) UnmarshalJSON(data []byte) error {
	type differenceJSON Difference
	var value struct {
		differenceJSON
		Metric json.RawMessage `json:"metric"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*d = Difference(value.differenceJSON)
	raw := bytes.TrimSpace(value.Metric)
	var key MetricKey
	if err := json.Unmarshal(raw, &key); err != nil {
		return err
	}
	if key.ID == "" {
		return fmt.Errorf("empty paired metric identity")
	}
	d.Metric = key.String()
	return nil
}
