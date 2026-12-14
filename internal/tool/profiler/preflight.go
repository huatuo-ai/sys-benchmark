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

package profiler

import (
	"fmt"
	"path/filepath"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
)

// Preflight resolves every binary/object dependency without attaching a profiler.
func Preflight(program config.Program, variables map[string]string) (map[string]string, error) {
	language, _ := config.Option(program.Args, "--language")
	var paths []string
	switch language {
	case "c", "go":
		mode, ok := config.Option(program.Args, "--cpu-mode")
		if !ok {
			mode = "oncpu"
		}
		if mode != "oncpu" && mode != "offcpu" {
			return nil, fmt.Errorf("unsupported CPU mode %q", mode)
		}
		paths = append(paths, filepath.Join(variables["evaluated_tool_dir"], "bpf", "native_"+mode+"_profiler.o"))
	case "java", "python":
		value, ok := config.Option(program.Args, "--tool-path")
		if !ok {
			return nil, fmt.Errorf("factor %s requires explicit --tool-path", program.Name)
		}
		dir, err := config.Render(value, variables)
		if err != nil {
			return nil, err
		}
		if language == "java" {
			paths = append(paths, filepath.Join(dir, "bin/asprof"), filepath.Join(dir, "lib/libasyncProfiler.so"))
		} else {
			paths = append(paths, filepath.Join(dir, "py-spy"))
		}
	default:
		return nil, fmt.Errorf("unsupported profiling language %q", language)
	}
	identities := make(map[string]string)
	for _, path := range paths {
		fingerprint, err := host.Fingerprint(path)
		if err != nil {
			return nil, err
		}
		identities[path+" SHA-256"] = fingerprint
	}
	return identities, nil
}
