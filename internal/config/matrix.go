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
	"slices"
	"strconv"
	"strings"
)

// Matrix maps native fio option names to ordered lists of values.
type Matrix map[string][]string

// IOCase describes one workload. Options contains its varying native arguments.
type IOCase struct {
	Mode    string   `json:"mode"`
	Block   string   `json:"block_size"`
	Depth   int      `json:"queue_depth"`
	Jobs    int      `json:"jobs"`
	Options []string `json:"options,omitempty"`
}

var axes = []string{"--rw", "--iodepth", "--bs", "--numjobs"}

func axisName(name string) string {
	switch name {
	case "--readwrite":
		return "--rw"
	case "--blocksize":
		return "--bs"
	}
	return name
}

// DescribeIO also reads native arguments from archives predating matrices.
func DescribeIO(args []string) (IOCase, error) {
	c := IOCase{
		Mode:  "read",
		Block: "4k",
		Depth: 1,
		Jobs:  1,
	}
	for i := 0; i < len(args); i++ {
		name, value, joined := strings.Cut(args[i], "=")
		name = axisName(name)
		if !slices.Contains(axes, name) {
			continue
		}
		if !joined && i+1 < len(args) {
			i++
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "--") {
			return c, fmt.Errorf("missing value for %s", name)
		}
		switch name {
		case "--rw":
			c.Mode = value
		case "--bs":
			c.Block = value
		case "--iodepth", "--numjobs":
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 {
				return c, fmt.Errorf("expected a positive integer for %s, got %q", name, value)
			}
			if name == "--iodepth" {
				c.Depth = n
			} else {
				c.Jobs = n
			}
		}
	}
	return c, nil
}

func axisValue(name, value string) (string, error) {
	switch name {
	case "--rw":
		if slices.Contains([]string{"read", "write", "randread", "randwrite"}, value) {
			return value, nil
		}
	case "--bs":
		n, err := ParseBlockBytes(value)
		if err == nil {
			return strconv.FormatUint(n, 10), nil
		}

	default:
		n, err := strconv.Atoi(value)
		if err == nil && n > 0 {
			return strconv.Itoa(n), nil
		}
	}
	return "", fmt.Errorf("invalid matrix value %q for %s", value, name)
}

// ParseBlockBytes decodes the byte counts and binary k/m/g suffixes in fio matrices.
func ParseBlockBytes(value string) (uint64, error) {
	s := strings.ToLower(value)
	scale := uint64(1)
	for _, suffix := range []string{"k", "m", "g"} {
		if strings.HasSuffix(s, suffix) {
			s = strings.TrimSuffix(s, suffix)
			switch suffix {
			case "k":
				scale = 1 << 10
			case "m":
				scale = 1 << 20
			case "g":
				scale = 1 << 30
			}
			break
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err == nil && n > 0 && n <= ^uint64(0)/scale {
		return n * scale, nil
	}
	return 0, fmt.Errorf("invalid fio block size %q", value)
}

// Expand visits axes in a fixed order independent of YAML map iteration.
func (m Matrix) Expand(fixed []string) ([]IOCase, error) {
	if m != nil && len(m) == 0 {
		return nil, fmt.Errorf("matrix must contain at least one axis")
	}
	for name, values := range m {
		if !slices.Contains(axes, name) || len(values) == 0 {
			return nil, fmt.Errorf("unknown or empty matrix axis %q", name)
		}
		for _, arg := range fixed {
			key, _, _ := strings.Cut(arg, "=")
			if axisName(key) == name {
				return nil, fmt.Errorf("option %s appears in args and matrix", name)
			}
		}
	}

	products := [][]string{nil}
	for _, name := range axes {
		values, ok := m[name]
		if !ok {
			continue
		}
		seen := make(map[string]bool)
		var next [][]string
		for _, value := range values {
			canonical, err := axisValue(name, value)
			if err != nil {
				return nil, err
			}
			if seen[canonical] {
				return nil, fmt.Errorf("empty or duplicate value %q for %s", value, name)
			}
			seen[canonical] = true
		}
		for _, options := range products {
			for _, value := range values {
				next = append(next, append(slices.Clone(options), name+"="+value))
			}
		}
		products = next
	}

	var cases []IOCase
	for _, options := range products {
		c, err := DescribeIO(append(slices.Clone(fixed), options...))
		if err != nil {
			return nil, err
		}
		c.Options = options
		cases = append(cases, c)
	}
	return cases, nil
}

// IncludesDirection identifies fio series expected even when no sample was valid.
func (c IOCase) IncludesDirection(direction string) bool {
	mode, _, _ := strings.Cut(c.Mode, ":")
	mode = strings.TrimPrefix(mode, "rand")
	switch mode {
	case "rw", "readwrite":
		return direction == "read" || direction == "write"
	case "trimwrite":
		return direction == "trim" || direction == "write"
	default:
		return mode == direction
	}
}
