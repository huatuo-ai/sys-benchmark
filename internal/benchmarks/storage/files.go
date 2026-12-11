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

package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

const jobFileSize = 64 << 20

// Each job gets its own prewritten file. Resetting write workloads happens
// before tracing or timed measurement in both groups.
func prepareFiles(ctx context.Context, dir string, inodes []uint64) error {
	zero, err := os.Open("/dev/zero")
	if err != nil {
		return err
	}
	defer zero.Close()

	for job := range inodes {
		if err = ctx.Err(); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(dir, "job."+strconv.Itoa(job)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return err
		}
		_, writeErr := io.CopyN(f, zero, jobFileSize)
		var stat syscall.Stat_t
		if err = errors.Join(writeErr, f.Sync(), syscall.Fstat(int(f.Fd()), &stat), f.Close()); err != nil {
			return err
		}

		inodes[job] = stat.Ino
	}

	return nil
}
