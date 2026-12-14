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
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type LoadKind string

const (
	LoadUnknown   LoadKind = ""
	LoadGenerator LoadKind = "loadgen"
	LoadFactor    LoadKind = "factor"
	LoadServer    LoadKind = "server"
)

type Program struct {
	Name    string          `yaml:"name" json:"name"`
	Load    LoadKind        `yaml:"load" json:"load"`
	Tool    string          `yaml:"tool" json:"tool"`
	Image   string          `yaml:"image,omitempty" json:"image,omitempty"`
	Command string          `yaml:"command,omitempty" json:"command,omitempty"`
	CPUs    string          `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	Args    []string        `yaml:"args" json:"args"`
	Matrix  ParameterMatrix `yaml:"matrix,omitempty" json:"matrix,omitempty"`
}

func (p *Program) resolveConfigDir(dir string) {
	replace := func(value string) string {
		return strings.ReplaceAll(value, "{config_dir}", dir)
	}
	p.Tool = replace(p.Tool)
	p.Command = replace(p.Command)
	for i := range p.Args {
		p.Args[i] = replace(p.Args[i])
	}
	for _, group := range p.Matrix {
		for _, axis := range group {
			for i := range axis.Values {
				axis.Values[i] = replace(axis.Values[i])
			}
		}
	}
}

type Dimension struct {
	Program string `json:"program"`
	Option  string `json:"option"`
	Value   string `json:"value"`
}

type Combination struct {
	Number     int         `json:"number"`
	Programs   []Program   `json:"programs"`
	Dimensions []Dimension `json:"dimensions,omitempty"`
}

func (c Combination) Description() string {
	var parts []string
	for _, d := range c.Dimensions {
		parts = append(parts, d.Program+" "+d.Option+"="+d.Value)
	}
	if len(parts) == 0 {
		return "固定参数"
	}
	return strings.Join(parts, " / ")
}

func (c Combination) Program(name string) (Program, bool) {
	for _, p := range c.Programs {
		if p.Name == name {
			return p, true
		}
	}
	return Program{}, false
}

// ParameterMatrix keeps YAML axis and group order; groups are alternatives.
type ParameterMatrix [][]Axis

type Axis struct {
	Option string   `json:"option"`
	Values []string `json:"values"`
}

func (m *ParameterMatrix) UnmarshalYAML(n *yaml.Node) error {
	nodes := []*yaml.Node{n}
	if n.Kind == yaml.SequenceNode {
		nodes = n.Content
	}
	if n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode {
		return fmt.Errorf("matrix must be an option mapping or a list of mappings")
	}
	var groups ParameterMatrix
	for _, node := range nodes {
		if node.Kind != yaml.MappingNode {
			return fmt.Errorf("matrix group must be an option mapping")
		}
		var group []Axis
		seen := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			option := node.Content[i].Value
			if !strings.HasPrefix(option, "--") || strings.ContainsAny(option, "= \t\n") || len(option) == 2 || seen[option] {
				return fmt.Errorf("invalid or duplicate matrix option %q", option)
			}
			seen[option] = true
			values := node.Content[i+1]
			if values.Kind != yaml.SequenceNode || len(values.Content) == 0 {
				return fmt.Errorf("matrix option %s requires a nonempty value list", option)
			}
			axis := Axis{Option: option}
			for _, value := range values.Content {
				if value.Kind != yaml.ScalarNode || value.Tag == "!!null" || value.Value == "" {
					return fmt.Errorf("invalid value for matrix option %s", option)
				}
				if slices.Contains(axis.Values, value.Value) {
					return fmt.Errorf("duplicate matrix value %q for %s", value.Value, option)
				}
				axis.Values = append(axis.Values, value.Value)
			}
			group = append(group, axis)
		}
		if len(group) == 0 && n.Kind == yaml.SequenceNode {
			return fmt.Errorf("matrix group must not be empty")
		}
		if len(group) > 0 {
			groups = append(groups, group)
		}
	}
	*m = groups
	return nil
}

func (m ParameterMatrix) MarshalYAML() (any, error) {
	node := &yaml.Node{
		Kind: yaml.SequenceNode,
		Tag:  "!!seq",
	}
	for _, group := range m {
		mapping := &yaml.Node{
			Kind: yaml.MappingNode,
			Tag:  "!!map",
		}
		for _, axis := range group {
			key := &yaml.Node{
				Kind:  yaml.ScalarNode,
				Tag:   "!!str",
				Value: axis.Option,
			}
			values := &yaml.Node{
				Kind: yaml.SequenceNode,
				Tag:  "!!seq",
			}
			for _, value := range axis.Values {
				values.Content = append(values.Content, &yaml.Node{
					Kind:  yaml.ScalarNode,
					Tag:   "!!str",
					Value: value,
				})
			}
			mapping.Content = append(mapping.Content, key, values)
		}
		node.Content = append(node.Content, mapping)
	}
	return node, nil
}

const maxCombinations = 10000

func ExpandPrograms(programs []Program) ([]Combination, error) {
	result := []Combination{{}}
	names := map[string]bool{}
	counts := map[LoadKind]int{}
	for _, p := range programs {
		if !programNamePattern.MatchString(p.Name) || names[p.Name] {
			return nil, fmt.Errorf("invalid or duplicate program name %q", p.Name)
		}
		names[p.Name] = true
		switch p.Load {
		case LoadGenerator, LoadFactor, LoadServer:
			counts[p.Load]++
		default:
			return nil, fmt.Errorf("program %s: load must be loadgen, factor or server", p.Name)
		}
		if p.Tool == "" {
			return nil, fmt.Errorf("program %s: tool is required", p.Name)
		}
		if p.Tool == "docker" {
			if !imageReferencePattern.MatchString(p.Image) {
				return nil, fmt.Errorf("program %s: use an image name with a tag or digest", p.Name)
			}
		} else if p.Image != "" || p.Command != "" {
			return nil, fmt.Errorf("program %s: image and command require tool docker", p.Name)
		}
		if p.CPUs != "" {
			if _, err := ParseCPUs(p.CPUs); err != nil {
				return nil, fmt.Errorf("program %s: %w", p.Name, err)
			}
		}
		variants := []Combination{{Programs: []Program{p}}}
		if len(p.Matrix) > 0 {
			variants = nil
			for _, group := range p.Matrix {
				choices := []Combination{{Programs: []Program{p}}}
				for _, axis := range group {
					for _, arg := range p.Args {
						name, _, _ := strings.Cut(arg, "=")
						if name == axis.Option || axisName(name) == axisName(axis.Option) {
							return nil, fmt.Errorf("program %s: %s appears in args and matrix", p.Name, axis.Option)
						}
					}
					if len(axis.Values) == 0 || len(choices) > maxCombinations/len(axis.Values) {
						return nil, fmt.Errorf("matrix exceeds %d combinations", maxCombinations)
					}
					var next []Combination
					for _, choice := range choices {
						for _, value := range axis.Values {
							cp := p
							cp.Matrix = nil
							cp.Args = append(slices.Clone(choice.Programs[0].Args), axis.Option+"="+value)
							dims := append(slices.Clone(choice.Dimensions), Dimension{
								Program: p.Name,
								Option:  axis.Option,
								Value:   value,
							})
							next = append(next, Combination{
								Programs:   []Program{cp},
								Dimensions: dims,
							})
						}
					}
					choices = next
				}
				variants = append(variants, choices...)
				if len(variants) > maxCombinations {
					return nil, fmt.Errorf("matrix exceeds %d combinations", maxCombinations)
				}
			}
		}
		if len(result) > maxCombinations/len(variants) {
			return nil, fmt.Errorf("matrix exceeds %d combinations", maxCombinations)
		}
		var next []Combination
		unique := map[string]bool{}
		for _, base := range result {
			for _, variant := range variants {
				cp := variant.Programs[0]
				cp.Matrix = nil
				cp.Args = slices.Clone(cp.Args)
				entry := Combination{
					Programs:   append(slices.Clone(base.Programs), cp),
					Dimensions: append(slices.Clone(base.Dimensions), variant.Dimensions...),
				}
				var key strings.Builder
				for _, prog := range entry.Programs {
					fmt.Fprintf(&key, "%q:%q;", prog.Name, prog.Args)
				}
				if unique[key.String()] {
					return nil, fmt.Errorf("duplicate parameter combination for %s", p.Name)
				}
				unique[key.String()] = true
				next = append(next, entry)
			}
		}
		result = next
	}
	if counts[LoadGenerator] == 0 || counts[LoadFactor] == 0 {
		return nil, fmt.Errorf("benchmark requires at least one loadgen and one factor; server is optional")
	}
	for i := range result {
		result[i].Number = i + 1
	}
	return result, nil
}

// ParseCPUs decodes a bounded Linux CPU-list without silently accepting overlaps.
func ParseCPUs(value string) ([]int, error) {
	var cpus []int
	seen := map[int]bool{}
	for _, part := range strings.Split(value, ",") {
		lo, hi, ranged := strings.Cut(part, "-")
		first, err := strconv.Atoi(lo)
		if err != nil || first < 0 || first > 1048575 {
			return nil, fmt.Errorf("invalid cpu set %q", value)
		}
		last := first
		if ranged {
			last, err = strconv.Atoi(hi)
			if err != nil || last < first || last > 1048575 {
				return nil, fmt.Errorf("invalid cpu set %q", value)
			}
		}
		if len(cpus)+last-first+1 > 65536 {
			return nil, fmt.Errorf("cpu set is too large")
		}
		for n := first; n <= last; n++ {
			if seen[n] {
				return nil, fmt.Errorf("duplicate cpu %d", n)
			}
			seen[n] = true
			cpus = append(cpus, n)
		}
	}
	return cpus, nil
}

var variablePattern = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_]*)\}`)
var imageReferencePattern = regexp.MustCompile(`^([A-Za-z0-9._:/@-]+/)?[A-Za-z0-9._@-]+:[A-Za-z0-9._:@-]+$`)
var programNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func variableName(name string) string {
	if name == "huatuo_dir" {
		return "evaluated_tool_dir"
	}
	return name
}

func Render(value string, variables map[string]string) (string, error) {
	var failure error
	rendered := variablePattern.ReplaceAllStringFunc(value, func(key string) string {
		name := variableName(key[1 : len(key)-1])
		replacement, ok := variables[name]
		if !ok {
			failure = fmt.Errorf("unavailable runtime variable %s", key)
			return key
		}
		return replacement
	})
	if strings.ContainsRune(rendered, 0) {
		return "", fmt.Errorf("command contains a nul byte")
	}
	return rendered, failure
}

func ValidateVariables(programs []Program) error {
	known := map[string]bool{}
	for _, key := range []string{"run_id", "round", "evaluated_tool_dir", "runtime_dir", "fio_dir", "fio_job_bytes", "raw_dir", "program_cpus", "warmup_seconds", "duration_seconds", "phase_seconds", "capture_seconds", "device", "workload_pid", "redis_host", "redis_port", "redis_prefix", "run_dir", "benchmark_bin", "server_host", "config_dir", "job_id"} {
		known[key] = true
	}
	for _, p := range programs {
		for _, value := range append([]string{p.Tool, p.Command}, p.Args...) {
			for _, match := range variablePattern.FindAllStringSubmatch(value, -1) {
				if !known[variableName(match[1])] {
					return fmt.Errorf("program %s: unknown variable %s", p.Name, match[0])
				}
			}
		}
	}
	return nil
}

// Option returns the last native long-option value, accepting both common forms.
func Option(args []string, name string) (string, bool) {
	value, found := "", false
	for i := 0; i < len(args); i++ {
		key, item, joined := strings.Cut(args[i], "=")
		if key != name {
			continue
		}
		found = true
		value = item
		if !joined && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			value = args[i+1]
			i++
		}
	}
	return value, found
}
