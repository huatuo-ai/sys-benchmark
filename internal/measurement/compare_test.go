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

import "testing"

func TestCompare(t *testing.T) {
	base := Sample{
		Round: 2,
		Group: "baseline",
		Metrics: map[string]float64{
			"IOPS":  100,
			"extra": 0,
		},
	}
	on := Sample{
		Round: 2,
		Group: "candidate",
		Metrics: map[string]float64{
			"IOPS":  80,
			"extra": 1,
		},
	}
	description := Description{Definitions: []Definition{
		{Key: MetricKey{ID: "IOPS"}, Required: true},
		{Key: MetricKey{ID: "extra"}, Required: true},
	}}

	d, err := Compare(on, base, &description)
	if err != nil || len(d) != 2 {
		t.Fatalf("compare %v: %v", d, err)
	}
	if d[0].Delta != -20 || *d[0].Percent != -20 || d[1].Percent != nil {
		t.Fatalf("bad differences: %+v", d)
	}
	delete(on.Metrics, "extra")
	if _, err = Compare(base, on, &description); err == nil {
		t.Fatal("compared incompatible metrics")
	}
}

func TestRejectCrossCasePair(t *testing.T) {
	a := Sample{
		Case:    1,
		Round:   1,
		Group:   "baseline",
		Metrics: map[string]float64{"read IOPS": 10},
	}
	b := a
	b.Case = 2
	b.Group = "candidate"
	if _, err := Compare(a, b, &Description{}); err == nil {
		t.Fatal("accepted samples from different combinations")
	}
}
