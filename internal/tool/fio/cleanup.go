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
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

// Cleanup releases only the private mount and files recorded by this run.
// mount -o loop gives the kernel an autoclear loop association on unmount.
func Cleanup(ctx context.Context, m *measurement.Manifest) error {
	root := m.Resources["private_root"]
	if root == "" {
		return nil
	}
	if !filepath.IsLocal(m.ID) || filepath.Base(m.ID) != m.ID {
		return fmt.Errorf("invalid run ID %q", m.ID)
	}
	prefix := DirectoryPrefix(m.Plan)
	external := prefix != ""
	if external {
		if !filepath.IsAbs(root) || !filepath.IsAbs(m.Directory) || m.Plan.StorageMode != config.StorageHostFile ||
			root != filepath.Join(prefix, "fio") {
			return fmt.Errorf("unexpected recorded fio directory %q", root)
		}
	} else if root != filepath.Join(m.Plan.Environment.WorkDir, ".huatuo-benchmark-"+m.ID) &&
		(m.Directory == "" || root != filepath.Join(m.Directory, "runtime", "fio")) {
		return fmt.Errorf("unexpected recorded work directory %q", root)
	}

	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if external {
			return nil
		}
		return fmt.Errorf("invalid private directory %s", root)
	}
	if external {
		owner, err := os.Readlink(filepath.Join(root, ownerLink))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.EINVAL) {
			return nil
		}
		if err != nil {
			return err
		}
		if owner != m.Directory {
			return nil
		}
	}

	switch m.Plan.StorageMode {
	case config.StorageHostFile:
		var jobs int
		if count, ok := m.Resources["fio_pool_jobs"]; ok {
			jobs, err = strconv.Atoi(count)
			if err != nil || jobs < 1 {
				return fmt.Errorf("invalid fio pool size %q in %s", count, m.Directory)
			}
		} else {
			for i, c := range m.Plan.Cases {
				if _, skipped := m.Skipped[i+1]; !skipped {
					jobs = max(jobs, c.Jobs)
				}
			}
		}
		for _, name := range []string{"read", "write"} {
			dir := filepath.Join(root, name)
			info, err := os.Lstat(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("invalid fio pool %s", dir)
			}
			for i := range jobs {
				path := filepath.Join(dir, "job."+strconv.Itoa(i))
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			if err := os.Remove(dir); err != nil {
				return err
			}
		}

		if external {
			if err := os.Remove(filepath.Join(root, ownerLink)); err != nil {
				return err
			}
			if m.Resources["fio_root_created"] != "true" {
				return nil
			}
		}
		return os.Remove(root)
	case "", config.StorageLoop:
		// Archives predating storage_mode always used a private loop mount.
	default:
		return fmt.Errorf("unknown archived iotracing storage_mode %q", m.Plan.StorageMode)
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	mnt := filepath.Join(root, "mnt")
	image := filepath.Join(root, "ext4.img")
	info, err = os.Lstat(mnt)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("invalid private mountpoint %s", mnt)
		}
		out, err := exec.CommandContext(ctx, "findmnt", "-n", "-o", "MAJ:MIN", "--mountpoint", mnt).Output()
		if err == nil {
			dev := strings.TrimSpace(string(out))
			if strings.Contains(dev, "/") {
				return fmt.Errorf("invalid mount device %q", dev)
			}
			backing, err := os.ReadFile(filepath.Join("/sys/dev/block", dev, "loop/backing_file"))
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(backing)) != image {
				return fmt.Errorf("mount %s does not belong to image %s", mnt, image)
			}
			if out, err = exec.CommandContext(ctx, "umount", mnt).CombinedOutput(); err != nil {
				return fmt.Errorf("unmount %s: %w: %s", mnt, err, out)
			}
		} else {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				return fmt.Errorf("inspect mount %s: %w", mnt, err)
			}
		}
	}
	for _, p := range []string{mnt, image, root} {
		if err = os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
