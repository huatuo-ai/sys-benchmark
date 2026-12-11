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

package result

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

const SchemaVersion = 2

type Command struct {
	Case  int      `json:"case,omitempty"`
	Round int      `json:"round,omitempty"`
	Group string   `json:"group,omitempty"`
	Argv  []string `json:"argv"`
}

type Manifest struct {
	Skipped   map[int]string    `json:"skipped,omitempty"`
	Baseline  string            `json:"baseline"`
	Candidate string            `json:"candidate"`
	ID        string            `json:"id"`
	Started   time.Time         `json:"started"`
	Schema    int               `json:"schema_version"`
	Plan      config.Plan       `json:"plan"`
	Hardware  map[string]string `json:"hardware"`
	Software  map[string]string `json:"software"`
	Resources map[string]string `json:"resources"`
	Commands  []Command         `json:"commands"`
}

type Sample struct {
	Case     int                `json:"case,omitempty"`
	Round    int                `json:"round"`
	Group    string             `json:"group"`
	Started  time.Time          `json:"started"`
	Finished time.Time          `json:"finished"`
	Raw      string             `json:"raw"`
	Metrics  map[string]float64 `json:"metrics,omitempty"`
	Evidence string             `json:"evidence,omitempty"`
	Error    string             `json:"error,omitempty"`
}

type Summary struct {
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

type Recorder struct {
	Case     int
	Dir      string
	Manifest *Manifest
}

func (r *Recorder) Record(round int, group string, argv []string) error {
	r.Manifest.Commands = append(r.Manifest.Commands, Command{
		Case:  r.Case,
		Round: round,
		Group: group,
		Argv:  argv,
	})
	return Save(filepath.Join(r.Dir, "manifest.json"), r.Manifest)
}
