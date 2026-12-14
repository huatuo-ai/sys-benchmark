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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

const (
	cleanupDone      = "complete"
	cleanupRecovered = "recovered"
)

type Status struct {
	PlannedPairs int       `json:"planned_pairs,omitempty"`
	Case         int       `json:"case,omitempty"`
	Cases        int       `json:"cases,omitempty"`
	CaseLabel    string    `json:"case_label,omitempty"`
	Completed    int       `json:"completed_cases,omitempty"`
	Skipped      int       `json:"skipped_cases,omitempty"`
	ID           string    `json:"id"`
	Scenario     string    `json:"scenario"`
	State        string    `json:"state"`
	Phase        string    `json:"phase"`
	Round        int       `json:"round"`
	Rounds       int       `json:"rounds"`
	Group        string    `json:"group"`
	Started      time.Time `json:"started"`
	Updated      time.Time `json:"updated"`
	ValidPairs   int       `json:"valid_pairs"`
	PID          int       `json:"pid"`
	BootID       string    `json:"boot_id"`
	StartTicks   string    `json:"start_ticks"`
	Error        string    `json:"error,omitempty"`
	Cleanup      string    `json:"cleanup,omitempty"`
}

func identity(pid int) (bootID, ticks string, err error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", "", err
	}
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", "", err
	}
	end := strings.LastIndexByte(string(b), ')')
	if end < 0 {
		return "", "", errors.New("invalid proc stat")
	}
	fields := strings.Fields(string(b[end+1:]))
	if len(fields) < 20 {
		return "", "", errors.New("missing proc start time")
	}
	if fields[0] == "Z" {
		return "", "", os.ErrNotExist
	}
	return strings.TrimSpace(string(boot)), fields[19], nil
}

func ReadStatus(dir string) (Status, error) {
	return readStatus(dir, filepath.Base(dir))
}

func readStatus(dir, id string) (Status, error) {
	var s Status
	if err := measurement.Load(filepath.Join(dir, "status.json"), &s); err != nil {
		return s, err
	}
	if s.ID != id {
		return s, fmt.Errorf("status ID does not match %s", dir)
	}
	s.Phase = measurement.PhaseLabel(s.Phase)
	s.Error = measurement.DiagnosticLabel(s.Error)
	// Recovery also reads cleanup markers written by older workers.
	switch s.Cleanup {
	case "已清理":
		s.Cleanup = cleanupDone
	case "已恢复清理":
		s.Cleanup = cleanupRecovered
	case "待核对上次运行资源":
		s.Cleanup = "pending resource check"
	}
	if s.State == "running" || s.State == "queued" {
		boot, ticks, err := identity(s.PID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return s, err
		}
		if boot != s.BootID || ticks != s.StartTicks {
			if s.State == "queued" {
				s.cancelQueued()
			} else {
				s.State = "interrupted"
				s.Cleanup = "pending resource check"
			}
		}
	}
	return s, nil
}

func (s *Status) cancelQueued() {
	s.State = "canceled"
	s.Phase = "batch stopped before start"
	s.Cleanup = cleanupDone
}

func Find(root, id string) (string, Status, error) {
	if id != "" {
		if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
			return "", Status{}, fmt.Errorf("invalid run id %q", id)
		}
		dir := filepath.Join(root, id)
		s, err := ReadStatus(dir)
		return dir, s, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", Status{}, err
	}
	var latest Status
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		s, err := ReadStatus(filepath.Join(root, e.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", Status{}, err
		}
		if s.State == "running" {
			return filepath.Join(root, s.ID), s, nil
		}
		if latest.ID == "" || s.Started.After(latest.Started) {
			latest = s
		}
	}
	if latest.ID == "" {
		return "", latest, fmt.Errorf("no runs in %s", root)
	}
	return filepath.Join(root, latest.ID), latest, nil
}
