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

package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Environment struct {
	RedisAddress     string `yaml:"redis_address,omitempty" json:"redis_address,omitempty"`
	KubernetesNode   string `yaml:"kubernetes_node,omitempty" json:"kubernetes_node,omitempty"`
	EvaluatedToolDir string `yaml:"evaluated_tool_dir" json:"evaluated_tool_dir"`
	LegacyHuatuoDir  string `yaml:"huatuo_dir,omitempty" json:"huatuo_dir,omitempty"`
	WorkDir          string `yaml:"work_dir" json:"work_dir"`
	ResultsDir       string `yaml:"results_dir" json:"results_dir"`
}

// NormalizeEvaluatedToolDir upgrades the environment from an older config or manifest.
func (e *Environment) NormalizeEvaluatedToolDir() error {
	if e.LegacyHuatuoDir != "" {
		if e.EvaluatedToolDir != "" && e.EvaluatedToolDir != e.LegacyHuatuoDir {
			return fmt.Errorf("environment.evaluated_tool_dir %q conflicts with huatuo_dir %q", e.EvaluatedToolDir, e.LegacyHuatuoDir)
		}
		e.EvaluatedToolDir = e.LegacyHuatuoDir
		e.LegacyHuatuoDir = ""
	}
	return nil
}

type Settings struct {
	Rounds   *int           `yaml:"rounds"`
	Order    *string        `yaml:"order"`
	Warmup   *time.Duration `yaml:"warmup"`
	Duration *time.Duration `yaml:"duration"`
}

type Benchmark struct {
	Retest         *RetestOptions `yaml:"retest,omitempty"`
	Programs       []Program      `yaml:"programs,omitempty"`
	StorageMode    *StorageMode   `yaml:"storage_mode,omitempty"`
	Matrix         Matrix         `yaml:"matrix,omitempty"`
	ScrapeInterval *time.Duration `yaml:"scrape_interval,omitempty"`
	Name           string         `yaml:"name"`
	Tool           *string        `yaml:"tool"`
	Args           *[]string      `yaml:"args,omitempty"`
	Settings       `yaml:",inline"`
}

type Config struct {
	Environment Environment `yaml:"environment"`
	Defaults    Settings    `yaml:"defaults,omitempty"`
	Benchmarks  []Benchmark `yaml:"benchmarks,omitempty"`
	Scenarios   []Benchmark `yaml:"scenarios,omitempty"`
	ImagesFile  string      `yaml:"images_file,omitempty"`
}

func Load(path string) (Config, error) {
	var cfg Config
	if err := decodeYAML(path, &cfg); err != nil {
		return cfg, err
	}
	configDir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return cfg, fmt.Errorf("resolve configuration directory for %s: %w", path, err)
	}
	// Bind source paths before archiving so workers do not depend on their cwd
	// or resolve {config_dir} relative to the archived bench.yaml.
	for _, entries := range [][]Benchmark{cfg.Benchmarks, cfg.Scenarios} {
		for i := range entries {
			for j := range entries[i].Programs {
				entries[i].Programs[j].resolveConfigDir(configDir)
			}
		}
	}
	for _, dir := range []*string{&cfg.Environment.ResultsDir, &cfg.Environment.WorkDir, &cfg.Environment.EvaluatedToolDir, &cfg.Environment.LegacyHuatuoDir, &cfg.ImagesFile} {
		if *dir != "" && !filepath.IsAbs(*dir) {
			abs, err := filepath.Abs(filepath.Join(filepath.Dir(path), *dir))
			if err != nil {
				return cfg, err
			}
			*dir = abs
		}
	}
	if err := cfg.Environment.NormalizeEvaluatedToolDir(); err != nil {
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	if cfg.Benchmarks != nil && cfg.Scenarios != nil {
		return cfg, errors.New("benchmarks and legacy scenarios cannot be used together")
	}
	if cfg.Environment.ResultsDir == "" && cfg.Environment.WorkDir == "" {
		return cfg, errors.New("environment.work_dir or legacy results_dir is required")
	}
	if cfg.Environment.ResultsDir == "" {
		cfg.Environment.ResultsDir = filepath.Join(cfg.Environment.WorkDir, "runs")
	}
	return cfg, nil
}

func decodeYAML(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err = dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err = dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("expected a single YAML document in %s", path)
	}
	return nil
}

// readImages also accepts YAML lists referenced by existing benchmark configurations.
func readImages(path string) ([]string, error) {
	switch filepath.Ext(path) {
	case ".yaml", ".yml":
		var images []string
		err := decodeYAML(path, &images)
		return images, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var images []string
	for line := range strings.SplitSeq(string(content), "\n") {
		image := strings.Trim(line, " \t\r")
		if image != "" && !strings.HasPrefix(image, "#") {
			images = append(images, image)
		}
	}
	return images, nil
}
