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

package measurement

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

const SchemaVersion = 4

type Command struct {
	Attempt   string          `json:"retest_attempt,omitempty"`
	Directory string          `json:"directory,omitempty"`
	Program   string          `json:"program,omitempty"`
	Load      config.LoadKind `json:"load,omitempty"`
	Started   time.Time       `json:"started,omitempty"`
	Finished  time.Time       `json:"finished,omitempty"`
	ExitCode  *int            `json:"exit_code,omitempty"`
	Stdout    string          `json:"stdout,omitempty"`
	Stderr    string          `json:"stderr,omitempty"`
	Case      int             `json:"case,omitempty"`
	Round     int             `json:"round,omitempty"`
	Group     string          `json:"group,omitempty"`
	Argv      []string        `json:"argv"`
}

type Manifest struct {
	// InitialSchema identifies unchanged sample journals after resuming an older run.
	InitialSchema int               `json:"initial_schema,omitempty"`
	Description   *Description      `json:"description,omitempty"`
	Directory     string            `json:"directory,omitempty"`
	Owned         []Resource        `json:"owned_resources,omitempty"`
	Images        map[string]string `json:"images,omitempty"`
	Skipped       map[int]string    `json:"skipped,omitempty"`
	Baseline      string            `json:"baseline"`
	Candidate     string            `json:"candidate"`
	ID            string            `json:"id"`
	Started       time.Time         `json:"started"`
	Schema        int               `json:"schema_version"`
	Plan          config.Plan       `json:"plan"`
	Hardware      map[string]string `json:"hardware"`
	Software      map[string]string `json:"software"`
	Resources     map[string]string `json:"resources"`
	Commands      []Command         `json:"commands"`
}

// FioPreparation records the file range and launch timing for one sample.
type FioPreparation struct {
	Pool         string        `json:"pool"`
	Inodes       []uint64      `json:"inodes"`
	BytesPerJob  int64         `json:"bytes_per_job"`
	BytesWritten int64         `json:"bytes_written"`
	Started      time.Time     `json:"started"`
	Finished     time.Time     `json:"finished,omitzero"`
	Scheduled    time.Time     `json:"scheduled,omitzero"`
	TracerReady  time.Time     `json:"tracer_ready,omitzero"`
	FioStarted   time.Time     `json:"fio_started,omitzero"`
	LaunchDelay  time.Duration `json:"launch_delay_ns"`
}

type Sample struct {
	Preparation   *FioPreparation   `json:"fio_preparation,omitempty"`
	InvalidReason string            `json:"invalid_reason,omitempty"`
	Missing       []Absence         `json:"missing_metrics,omitempty"`
	Window        Window            `json:"window,omitempty"`
	Diagnostics   Metrics           `json:"diagnostics,omitempty"`
	Profiles      []ProfileEvidence `json:"profiles,omitempty"`
	Case          int               `json:"case,omitempty"`
	Round         int               `json:"round"`
	Group         string            `json:"group"`
	Started       time.Time         `json:"started"`
	Finished      time.Time         `json:"finished"`
	Raw           string            `json:"raw"`
	Metrics       Metrics           `json:"metrics,omitempty"`
	Evidence      string            `json:"evidence,omitempty"`
	Error         string            `json:"error,omitempty"`
}

type Summary struct {
	CaseRounds  map[int]int  `json:"case_rounds,omitempty"`
	Retest      *RetestLog   `json:"-"`
	Schema      int          `json:"schema_version"`
	ID          string       `json:"id"`
	ValidPairs  int          `json:"valid_pairs"`
	Samples     []Sample     `json:"samples"`
	Differences []Difference `json:"differences"`
	Error       string       `json:"error,omitempty"`
	Cleanup     string       `json:"cleanup"`
}

func Save(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func Load(path string, value any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, value); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func Append(path string, value any) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

type Archive struct {
	Attempt  string
	Summary  *Summary
	Case     int
	Dir      string
	Manifest *Manifest
}

func (r *Archive) AddCommand(round int, group string, argv []string) error {
	r.Manifest.Commands = append(r.Manifest.Commands, Command{
		Attempt: r.Attempt,
		Case:    r.Case,
		Round:   round,
		Group:   group,
		Argv:    argv,
	})
	return Save(filepath.Join(r.Dir, "manifest.json"), r.Manifest)
}

// Window is the actual timed interval, excluding preparation and output encoding.
type Window struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
}

// Reading contains only the business interval, excluding setup and encoding.
type Reading struct {
	Start          time.Time          `json:"start"`
	Finish         time.Time          `json:"finish"`
	Metrics        map[string]float64 `json:"metrics"`
	Completed      uint64             `json:"completed,omitempty"`
	LatencyBuckets []uint64           `json:"latency_buckets,omitempty"`
	LatencySchema  string             `json:"latency_schema,omitempty"`
}

type ProfileEvidence struct {
	Kind     string    `json:"kind,omitempty"`
	Program  string    `json:"program"`
	PIDs     []int     `json:"pids"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Files    []string  `json:"files"`
	Weight   uint64    `json:"weight"`
}

// Resource persists ownership before acquisition so interruption cleanup is bounded.
type Resource struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Program    string `json:"program"`
	ID         string `json:"id,omitempty"`
	PID        int    `json:"pid,omitempty"`
	BootID     string `json:"boot_id,omitempty"`
	StartTicks string `json:"start_ticks,omitempty"`
	State      string `json:"state"`
}

// Validate checks the summary against the frozen measurement description.
func (archive *Archive) Validate() error {
	m, s := archive.Manifest, archive.Summary
	if m.Schema != SchemaVersion || s.Schema != m.Schema || s.ID != m.ID {
		return fmt.Errorf("incompatible or mismatched report archive")
	}
	if m.Description == nil || len(m.Plan.Tools) == 0 || m.Plan.Method == config.MethodUnknown {
		return fmt.Errorf("missing frozen tool description")
	}

	for _, sample := range s.Samples {
		if err := m.Description.ValidateMetrics(sample.Metrics, false, sample.Error == "" && sample.InvalidReason == ""); err != nil {
			return err
		}
		if err := m.Description.ValidateMetrics(sample.Diagnostics, true, false); err != nil {
			return err
		}
	}
	for _, difference := range s.Differences {
		if err := m.Description.ValidateMetrics(Metrics{difference.Metric: difference.Baseline}, false, false); err != nil {
			return err
		}
		if err := m.Description.ValidateMetrics(Metrics{difference.Metric: difference.Candidate}, false, false); err != nil {
			return err
		}
	}

	return nil
}
