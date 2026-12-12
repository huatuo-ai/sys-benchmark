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

package fio

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

func TestCleanupPartialHostFiles(t *testing.T) {
	workDir := t.TempDir()
	root := filepath.Join(workDir, ".huatuo-benchmark-partial")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}

	m := result.Manifest{
		ID: "partial",
		Plan: config.Plan{
			Environment: config.Environment{WorkDir: workDir},
			StorageMode: config.StorageHostFile,
			Cases:       []config.IOCase{{Jobs: 2}},
		},
		Resources: map[string]string{"private_root": root},
	}
	pool := filepath.Join(root, "read")
	if err := os.Mkdir(pool, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(workDir, "job.0"), filepath.Join(pool, "job.0"), filepath.Join(root, "keep")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}

	if err := Cleanup(t.Context(), &m); err == nil {
		t.Fatal("expected an error removing a nonempty private directory")
	}
	if _, err := os.Stat(filepath.Join(pool, "job.0")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial job file still present: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "keep")); err != nil {
		t.Fatalf("unrelated file was removed: %v", err)
	}
	for range 2 {
		if err := Cleanup(t.Context(), &m); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := os.Stat(filepath.Join(workDir, "job.0")); err != nil {
		t.Fatalf("file outside run directory was removed: %v", err)
	}
}

func TestCleanupLoopImage(t *testing.T) {
	for _, mode := range []config.StorageMode{"", config.StorageLoop} {
		workDir := t.TempDir()
		root := filepath.Join(workDir, ".huatuo-benchmark-partial")
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "ext4.img"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		m := result.Manifest{
			ID: "partial",
			Plan: config.Plan{
				Environment: config.Environment{WorkDir: workDir},
				StorageMode: mode,
			},
			Resources: map[string]string{"private_root": root},
		}
		if err := Cleanup(t.Context(), &m); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("loop directory still present for mode %q: %v", mode, err)
		}
	}
}
