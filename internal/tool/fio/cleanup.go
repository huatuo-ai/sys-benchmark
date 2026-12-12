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
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

// Cleanup removes only the private host files owned by this run.
func Cleanup(ctx context.Context, m *measurement.Manifest) error {
	root := m.Resources["private_root"]
	if root == "" {
		return nil
	}
	if m.Directory == "" || !filepath.IsLocal(m.ID) || filepath.Base(m.ID) != m.ID || root != filepath.Join(m.Directory, "runtime", "fio") {
		return fmt.Errorf("unexpected owned work directory %q", root)
	}
	if m.Plan.StorageMode != config.StorageHostFile {
		return fmt.Errorf("unsupported storage mode %q", m.Plan.StorageMode)
	}

	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("invalid private directory %s", root)
	}

	var jobs int
	for i, c := range m.Plan.Cases {
		if _, skipped := m.Skipped[i+1]; !skipped {
			jobs = max(jobs, c.Jobs)
		}
	}
	for i := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(root, "job."+strconv.Itoa(i))
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	return os.Remove(root)
}
