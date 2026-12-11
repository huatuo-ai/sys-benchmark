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

package huatuo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func CheckConflict() error {
	files, err := filepath.Glob("/proc/[0-9]*/comm")
	if err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		switch strings.TrimSpace(string(b)) {
		case "huatuo-bamai", "iotracing", "profiler":
			return fmt.Errorf("conflicting Huatuo process %s (%s)", filepath.Base(filepath.Dir(f)), strings.TrimSpace(string(b)))
		}
	}
	return nil
}
