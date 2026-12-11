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
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ArchiveDirectory(roots []string, id string) (string, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
		return "", fmt.Errorf("invalid run id %q", id)
	}
	found := ""
	for _, root := range roots {
		path := filepath.Join(root, id)
		info, err := os.Stat(filepath.Join(path, "manifest.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("invalid archive manifest %s", path)
		}
		if found != "" && found != path {
			return "", fmt.Errorf("ambiguous run id %s in %s and %s", id, found, path)
		}
		found = path
	}
	if found == "" {
		return "", fmt.Errorf("run %s not found in configured archive roots", id)
	}
	return found, nil
}

func FindInRoots(roots []string, id string) (string, Status, error) {
	if id != "" {
		dir, err := ArchiveDirectory(roots, id)
		if err != nil {
			return "", Status{}, err
		}
		status, err := ReadStatus(dir)
		return dir, status, err
	}
	var latest Status
	selected := ""
	for _, root := range roots {
		dir, status, err := Find(root, "")
		if os.IsNotExist(err) || err != nil && strings.HasPrefix(err.Error(), "no runs in ") {
			continue
		}
		if err != nil {
			return "", Status{}, err
		}
		if selected == "" || status.State == "running" && latest.State != "running" || status.State == latest.State && status.Started.After(latest.Started) || latest.State != "running" && status.Started.After(latest.Started) {
			latest = status
			selected = dir
		}
	}
	if selected == "" {
		return "", latest, fmt.Errorf("no runs in configured archive roots")
	}
	return selected, latest, nil
}
