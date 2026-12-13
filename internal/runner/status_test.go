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

package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

func TestFind(t *testing.T) {
	root := t.TempDir()
	boot, ticks, err := identity(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	s := Status{
		State:      "running",
		Started:    time.Now(),
		PID:        os.Getpid(),
		BootID:     boot,
		StartTicks: ticks,
		ID:         "old",
	}
	save := func() {
		t.Helper()
		dir := filepath.Join(root, s.ID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := measurement.Save(filepath.Join(dir, "status.json"), s); err != nil {
			t.Fatal(err)
		}
	}
	save()
	s.ID = "new"
	s.StartTicks = "reused"
	s.Started = s.Started.Add(time.Minute)
	save()
	_, active, err := Find(root, "")
	if err != nil || active.ID != "old" {
		t.Fatalf("active run = %+v, %v", active, err)
	}
	_, stale, err := Find(root, "new")
	if err != nil || stale.State != "interrupted" {
		t.Fatalf("stale run = %+v, %v", stale, err)
	}
	if _, _, err = Find(root, "../outside"); err == nil {
		t.Fatal("accepted invalid ID")
	}
}
