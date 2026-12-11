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

package workload

import (
	"path/filepath"
	"testing"
	"time"
)

func TestParseMemtier(t *testing.T) {
	p := filepath.Join("..", "..", "integration", "testdata", "test_memtier.json")
	m, err := ParseMemtier(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if m.Metrics["Redis ops/s"] != 642.44 || m.Metrics["Redis P99 ms"] != 9.279 || !m.Finish.After(m.Start) {
		t.Fatalf("unexpected memtier result: %+v", m)
	}
	if _, err = ParseMemtier(p, time.Minute); err == nil {
		t.Fatal("accepted short measurement")
	}
}
