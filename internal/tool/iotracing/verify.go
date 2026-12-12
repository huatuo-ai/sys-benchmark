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

package iotracing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

func Verify(raw, device string, fileInodes []uint64) (uint64, error) {
	var snapshot struct {
		Failure   string `json:"failure_reason"`
		Processes []struct {
			Files []struct {
				Inode uint64 `json:"inode"`
				Major uint32 `json:"major"`
				Minor uint32 `json:"minor"`
				Read  uint64 `json:"fs_read_bps"`
				Write uint64 `json:"fs_write_bps"`
			} `json:"total_files"`
		} `json:"process_file_io_stats"`
	}
	b, err := os.ReadFile(filepath.Join(raw, "iotracing.json"))
	if err != nil {
		return 0, err
	}
	if err = json.Unmarshal(b, &snapshot); err != nil {
		return 0, fmt.Errorf("decode iotracing snapshot: %w", err)
	}
	if snapshot.Failure != "" {
		return 0, fmt.Errorf("iotracing reported %s", snapshot.Failure)
	}
	for _, p := range snapshot.Processes {
		for _, f := range p.Files {
			if (f.Read > 0 || f.Write > 0) && f.Inode != 0 && slices.Contains(fileInodes, f.Inode) &&
				fmt.Sprintf("%d:%d", f.Major, f.Minor) == device {
				return f.Inode, nil
			}
		}
	}
	return 0, fmt.Errorf("no measured fio workload file on device %s (expected inodes %v)", device, fileInodes)
}
