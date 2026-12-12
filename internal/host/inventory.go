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

package host

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

func CommandOutput(ctx context.Context, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("未获取 (%v) %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out))
}

func Inventory(ctx context.Context, work string) (map[string]string, map[string]string) {
	hardware := map[string]string{
		"CPU / NUMA": CommandOutput(ctx, "lscpu"),
		"内存":         firstLine("/proc/meminfo"),
		"块设备（容量字节）":  CommandOutput(ctx, "lsblk", "-b", "-o", "NAME,TYPE,PKNAME,MAJ:MIN,SIZE,MODEL"),
	}
	// The private working directory may be created later during preparation.
	for work != "" {
		if _, err := os.Stat(work); err == nil {
			break
		}
		parent := filepath.Dir(work)
		if parent == work {
			break
		}
		work = parent
	}
	disk := CommandOutput(ctx, "findmnt", "-n", "-T", work, "-o", "SOURCE")
	if strings.HasPrefix(disk, "/dev/") {
		hardware["工作盘设备链"] = CommandOutput(ctx, "lsblk", "-s", "-b", "-r", "-n", "-o", "NAME,TYPE,SIZE,MODEL", disk)
	}
	var adapters []string
	interfaces, _ := filepath.Glob("/sys/class/net/*")
	for _, device := range interfaces {
		name := filepath.Base(device)
		if name == "lo" {
			continue
		}
		if _, err := os.Stat(filepath.Join(device, "ifindex")); err != nil {
			continue
		}
		parts := []string{name}
		bus, err := filepath.EvalSymlinks(filepath.Join(device, "device"))
		if err == nil {
			model := CommandOutput(ctx, "lspci", "-D", "-s", filepath.Base(bus))
			if _, description, ok := strings.Cut(model, ": "); ok && !strings.HasPrefix(model, "未获取") {
				parts = append(parts, strings.TrimSpace(description))
			} else {
				vendor, _ := os.ReadFile(filepath.Join(device, "device", "vendor"))
				id, _ := os.ReadFile(filepath.Join(device, "device", "device"))
				if len(vendor) > 0 && len(id) > 0 {
					parts = append(parts, "PCI "+strings.TrimSpace(string(vendor))+":"+strings.TrimSpace(string(id)))
				}
			}
		} else if path, err := filepath.EvalSymlinks(device); err == nil && strings.Contains(path, "/virtual/net/") {
			parts = append(parts, "虚拟网卡")
		}
		if mtu, err := os.ReadFile(filepath.Join(device, "mtu")); err == nil {
			parts = append(parts, "MTU "+strings.TrimSpace(string(mtu)))
		}
		adapters = append(adapters, strings.Join(parts, "，"))
	}
	hardware["网卡"] = strings.Join(adapters, "；")
	// systemd-detect-virt returns exit status 1 for bare metal.
	virt := exec.CommandContext(ctx, "systemd-detect-virt")
	out, err := virt.Output()
	if len(out) > 0 {
		hardware["虚拟化"] = strings.TrimSpace(string(out))
	} else {
		hardware["虚拟化"] = fmt.Sprintf("未获取 (%v)", err)
	}
	osRelease, err := os.ReadFile("/etc/os-release")
	if err != nil {
		osRelease = []byte("未获取: " + err.Error())
	}
	version := "development"
	if info, ok := debug.ReadBuildInfo(); ok {
		version = info.Main.Version + " (" + info.GoVersion + ")"
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				version += " " + s.Value
			}
		}
	}
	software := map[string]string{
		"Linux":         string(osRelease),
		"内核与架构":         CommandOutput(ctx, "uname", "-srmo"),
		"工作盘挂载":         CommandOutput(ctx, "findmnt", "-T", work, "-o", "TARGET,SOURCE,FSTYPE,OPTIONS"),
		"sys-benchmark": version,
	}
	return hardware, software
}

func firstLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "未获取: " + err.Error()
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return line
}

func Fingerprint(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x  %s", h.Sum(nil), filepath.Clean(path)), nil
}
