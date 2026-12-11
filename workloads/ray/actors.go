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

package ray

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/driver"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"
)

//go:embed arithmetic.py
var arithmetic []byte

type Evaluation struct {
	*execution.Evaluation
}

type identity struct {
	PIDs       []int  `json:"pids"`
	Actors     int    `json:"actors"`
	Iterations int    `json:"iterations"`
	Checksum   uint64 `json:"checksum"`
}

func (e *Evaluation) Prepare(ctx context.Context) ([]host.Process, error) {
	if err := e.SaveAsset("arithmetic.py", arithmetic); err != nil {
		return nil, err
	}
	if err := e.StartServers(ctx); err != nil {
		return nil, err
	}
	c := e.Servers["ray"]
	e.Variables["server_host"] = c.IP
	url := "http://" + c.IP + ":7070/readyz"
	h := driver.NewHTTP()
	defer h.Client.CloseIdleConnections()
	if err := h.Ready(ctx, url); err != nil {
		return nil, err
	}
	var expected identity
	if err := h.JSON(ctx, http.MethodGet, url, "", &expected); err != nil {
		return nil, err
	}
	if expected.Actors < 1 || expected.Actors > 64 || len(expected.PIDs) != expected.Actors {
		return nil, fmt.Errorf("invalid Ray actor identity response")
	}
	children, err := host.ProcessTree(c.Identity, "ray::Arithmetic")
	if err != nil {
		return nil, err
	}
	var processes []host.Process
	var pids []string
	seen := map[int]bool{}
	for _, child := range children {
		data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(child.PID), "status"))
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.HasPrefix(line, "NSpid:") {
				continue
			}
			fields := strings.Fields(line)
			inner, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil || !slices.Contains(expected.PIDs, inner) || seen[inner] {
				return nil, fmt.Errorf("unexpected Ray actor namespace PID: %s", line)
			}
			seen[inner] = true
			processes = append(processes, child)
			pids = append(pids, strconv.Itoa(child.PID))
		}
	}
	if len(processes) != expected.Actors {
		return nil, fmt.Errorf("Ray requires all %d fixed actors, found %d host processes", expected.Actors, len(processes))
	}
	e.Variables["workload_pid"] = strings.Join(pids, ",")
	if err = result.Save(filepath.Join(e.Raw, "actors.json"), expected); err != nil {
		return nil, err
	}
	if err = result.Save(filepath.Join(e.Raw, "business-processes.json"), processes); err != nil {
		return nil, err
	}
	return processes, nil
}

// Load requests a phase on the existing actors. Its window is the worker-side
// interval, so HTTP setup and JSON transfer cannot inflate task throughput.
func Load(ctx context.Context, url, output string, duration time.Duration) (result.Measurement, error) {
	h := driver.NewHTTP()
	h.Client.Timeout = duration + 2*time.Minute
	defer h.Client.CloseIdleConnections()
	var before, after identity
	if err := h.JSON(ctx, http.MethodGet, url+"/readyz", "", &before); err != nil {
		return result.Measurement{}, err
	}
	var response struct {
		result.Measurement
		PIDs      []int    `json:"pids"`
		Completed uint64   `json:"completed"`
		Checksum  uint64   `json:"checksum"`
		Buckets   []uint64 `json:"latency_buckets"`
	}
	if err := h.JSON(ctx, http.MethodGet, fmt.Sprintf("%s/run?duration=%d", url, int64(duration/time.Second)), "", &response); err != nil {
		return result.Measurement{}, err
	}
	if err := h.JSON(ctx, http.MethodGet, url+"/readyz", "", &after); err != nil {
		return result.Measurement{}, err
	}
	if !slices.Equal(before.PIDs, response.PIDs) || !slices.Equal(before.PIDs, after.PIDs) || response.Checksum != before.Checksum || response.Completed == 0 {
		return result.Measurement{}, fmt.Errorf("Ray actor identity or computation changed")
	}
	if err := result.Save(output+".actors.json", response); err != nil {
		return result.Measurement{}, err
	}
	response.Measurement.Completed = response.Completed
	response.Measurement.LatencyBuckets = response.Buckets
	response.Measurement.LatencySchema = "microseconds-1..1000, then 1000*1.01^(index-1000) microseconds; upper bounds"
	return response.Measurement, nil
}
