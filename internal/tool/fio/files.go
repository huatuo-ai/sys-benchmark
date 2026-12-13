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
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

const (
	jobFileSize     = 32 << 20
	launchInterval  = 3 * time.Second
	launchTolerance = 250 * time.Millisecond
)

type filePool struct {
	directory string
	inodes    []uint64
}

// At creation, each file is exclusive. Subsequent writes start at offset zero
// on the same open inode, without truncating or reallocating the file.
func (p *filePool) overwrite(ctx context.Context, prep *measurement.FioPreparation, create bool) error {
	zero, err := os.Open("/dev/zero")
	if err != nil {
		return err
	}
	defer zero.Close()

	flags := os.O_WRONLY | syscall.O_NOFOLLOW
	if create {
		flags |= os.O_CREATE | os.O_EXCL
	}
	for job := range prep.Inodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(p.directory, "job."+strconv.Itoa(job))
		f, err := os.OpenFile(path, flags, 0600)
		if err != nil {
			return err
		}
		var st syscall.Stat_t
		if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
			return errors.Join(err, f.Close())
		}
		if st.Mode&syscall.S_IFMT != syscall.S_IFREG || (!create && (st.Ino != p.inodes[job] || st.Size != jobFileSize)) {
			return errors.Join(fmt.Errorf("unexpected fio file identity or size: %s", path), f.Close())
		}

		n, err := io.CopyN(f, zero, jobFileSize)
		prep.BytesWritten += n
		if err == nil {
			err = f.Sync()
		}
		if job == len(prep.Inodes)-1 && err == nil {
			prep.Finished = time.Now()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("prepare %s: %w", path, err)
		}

		prep.Inodes[job] = st.Ino
	}

	return nil
}
