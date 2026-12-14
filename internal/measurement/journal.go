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
	"bufio"
	"fmt"
	"os"
)

// ReplayPairs reconstructs measurements from the acquisition journal without
// starting workloads. Incomplete pairs contain evidence but contribute no values.
func ReplayPairs(path string, m *Manifest, legacy, partial bool) (*Summary, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &Summary{
		Schema: m.Schema,
		ID:     m.ID,
	}
	pairs := make(map[[2]int]map[string]int)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 4<<20)
	for scan.Scan() {
		var sample Sample
		if err := DecodeSample(scan.Bytes(), m, legacy, &sample); err != nil {
			if partial && !scan.Scan() && scan.Err() == nil {
				s.Error = fmt.Sprintf("incomplete sample journal: %v", err)
				break
			}
			return nil, err
		}
		if sample.Round < 1 || (sample.Group != "baseline" && sample.Group != "candidate") {
			return nil, fmt.Errorf("invalid sample in %s", path)
		}
		key := [2]int{sample.Case, sample.Round}
		arms := pairs[key]
		if arms == nil {
			arms = make(map[string]int)
			pairs[key] = arms
		}
		if _, exists := arms[sample.Group]; exists {
			return nil, fmt.Errorf("duplicate case %d round %d %s", sample.Case, sample.Round, sample.Group)
		}
		arms[sample.Group] = len(s.Samples)
		s.Samples = append(s.Samples, sample)
		if len(arms) != 2 {
			continue
		}
		a, b := s.Samples[arms["baseline"]], s.Samples[arms["candidate"]]
		if a.Error != "" || b.Error != "" || a.InvalidReason != "" || b.InvalidReason != "" {
			continue
		}
		ds, err := Compare(a, b, m.Description)
		if err != nil {
			return nil, err
		}
		s.Differences = append(s.Differences, ds...)
		s.ValidPairs++
	}
	return s, scan.Err()
}
