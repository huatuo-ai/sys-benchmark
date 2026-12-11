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

package flink

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/driver"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"
)

//go:embed job.sql
var jobSQL []byte

var errCounterPending = errors.New("Flink sink counter has not reached the REST metric cache")

type Evaluation struct {
	*execution.Evaluation
}

type job struct {
	ID    string `json:"jid"`
	Name  string `json:"name"`
	State string `json:"state"`
	Plan  struct {
		Nodes []struct {
			ID     string `json:"id"`
			Inputs []struct {
				ID string `json:"id"`
			} `json:"inputs"`
		} `json:"nodes"`
	} `json:"plan"`
	Vertices []struct {
		ID          string         `json:"id"`
		Name        string         `json:"name"`
		Status      string         `json:"status"`
		Parallelism int            `json:"parallelism"`
		Tasks       map[string]int `json:"tasks"`
	} `json:"vertices"`
}

func (e *Evaluation) Prepare(ctx context.Context) ([]host.Process, error) {
	if err := e.SaveAsset("job.sql", jobSQL); err != nil {
		return nil, err
	}
	if err := e.StartServers(ctx); err != nil {
		return nil, err
	}
	processes, err := e.Business(ctx, "taskmanager", "org.apache.flink.runtime.taskexecutor.TaskManagerRunner")
	if err != nil {
		return nil, err
	}
	e.Variables["server_host"] = e.Servers["jobmanager"].IP
	url := "http://" + e.Variables["server_host"] + ":8081"
	h := driver.NewHTTP()
	defer h.Client.CloseIdleConnections()
	if err = h.Ready(ctx, url+"/overview"); err != nil {
		return nil, err
	}
	startup, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if _, err = e.Servers["jobmanager"].Exec(startup, "/opt/flink/bin/sql-client.sh", "-Dexecution.target=remote", "-Drest.address=jobmanager", "-Drest.port=8081", "-f", "/work/job.sql"); err != nil {
		return nil, err
	}
	for {
		var overview struct {
			Jobs []job `json:"jobs"`
		}
		if err = h.JSON(startup, http.MethodGet, url+"/jobs/overview", "", &overview); err != nil {
			return nil, err
		}
		if len(overview.Jobs) == 1 && overview.Jobs[0].Name == "huatuo-benchmark" {
			id := overview.Jobs[0].ID
			var details job
			if err = h.JSON(startup, http.MethodGet, url+"/jobs/"+id, "", &details); err != nil {
				return nil, err
			}
			if details.State == "FAILED" || details.State == "CANCELED" || details.State == "FINISHED" {
				_ = result.Save(filepath.Join(e.Raw, "job.json"), details)
				var exceptions json.RawMessage
				if failure := h.JSON(startup, http.MethodGet, url+"/jobs/"+id+"/exceptions", "", &exceptions); failure == nil {
					_ = result.Save(filepath.Join(e.Raw, "job-exceptions.json"), exceptions)
				}
				return nil, fmt.Errorf("Flink job stopped before measurement: %s", details.State)
			}
			if details.State == "RUNNING" && len(details.Vertices) > 0 {
				running := true
				for _, vertex := range details.Vertices {
					running = running && vertex.Status == "RUNNING" && vertex.Tasks["RUNNING"] == vertex.Parallelism
				}
				if running {
					e.Variables["job_id"] = id
					if err = result.Save(filepath.Join(e.Raw, "job.json"), details); err != nil {
						return nil, err
					}
					return processes, nil
				}
			}
		}
		select {
		case <-startup.Done():
			return nil, fmt.Errorf("Flink job readiness: %w", startup.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type counter struct {
	At    time.Time `json:"at"`
	Count float64   `json:"sink_rows"`
}

// Load reads the terminal sink counter. It never substitutes source production
// or REST request latency for completed processing or business P99.
func Load(ctx context.Context, url, id, output string, duration time.Duration) (result.Measurement, error) {
	var measured result.Measurement
	h := driver.NewHTTP()
	defer h.Client.CloseIdleConnections()
	var vertices []string
	read := func() (counter, error) {
		var details job
		if err := h.JSON(ctx, http.MethodGet, url+"/jobs/"+id, "", &details); err != nil {
			return counter{}, err
		}
		if details.State != "RUNNING" {
			return counter{}, fmt.Errorf("Flink job is %s", details.State)
		}
		consumed := map[string]bool{}
		for _, node := range details.Plan.Nodes {
			for _, input := range node.Inputs {
				consumed[input.ID] = true
			}
		}
		var sinks []string
		for _, node := range details.Plan.Nodes {
			if !consumed[node.ID] {
				sinks = append(sinks, node.ID)
			}
		}
		for _, vertex := range details.Vertices {
			if vertex.Status != "RUNNING" || vertex.Tasks["RUNNING"] != vertex.Parallelism {
				return counter{}, fmt.Errorf("Flink vertex %s stopped or restarted", vertex.Name)
			}
		}
		if len(sinks) != 1 || len(vertices) > 0 && sinks[0] != vertices[0] {
			return counter{}, fmt.Errorf("Flink requires a stable terminal sink vertex")
		}
		vertices = sinks
		var metrics []struct {
			ID  string   `json:"id"`
			Sum *float64 `json:"sum"`
		}
		if err := h.JSON(ctx, http.MethodGet, url+"/jobs/"+id+"/vertices/"+sinks[0]+"/subtasks/metrics?get=numRecordsIn&agg=sum", "", &metrics); err != nil {
			return counter{}, err
		}
		if len(metrics) != 1 || metrics[0].ID != "numRecordsIn" || metrics[0].Sum == nil || math.IsNaN(*metrics[0].Sum) || math.IsInf(*metrics[0].Sum, 0) || *metrics[0].Sum < 0 {
			if len(metrics) == 0 {
				return counter{}, errCounterPending
			}
			return counter{}, fmt.Errorf("Flink sink counter is unavailable")
		}
		return counter{
			At:    time.Now(),
			Count: *metrics[0].Sum,
		}, nil
	}
	var first counter
	startup, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		var err error
		first, err = read()
		if err == nil {
			break
		}
		if !errors.Is(err, errCounterPending) {
			return measured, err
		}
		select {
		case <-startup.Done():
			return measured, fmt.Errorf("Flink counter readiness: %w", startup.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	rows := []counter{first}
	// The first REST response can predate this invocation. Prime the fetcher
	// and use only observed cache transitions as interval endpoints.
	prime := first
	for {
		select {
		case <-startup.Done():
			return measured, fmt.Errorf("Flink fresh counter readiness: %w", startup.Err())
		case <-time.After(100 * time.Millisecond):
		}
		next, err := read()
		if err != nil {
			return measured, err
		}
		if next.Count < prime.Count {
			return measured, fmt.Errorf("Flink sink counter reset")
		}
		rows = append(rows, next)
		if next.Count > prime.Count {
			first = next
			break
		}
	}
	last := first
	for {
		select {
		case <-ctx.Done():
			return measured, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		next, err := read()
		if err != nil {
			return measured, err
		}
		if next.Count < last.Count {
			return measured, fmt.Errorf("Flink sink counter reset")
		}
		rows = append(rows, next)
		if next.Count == last.Count {
			continue
		}
		last = next
		if last.At.Sub(first.At) >= duration {
			break
		}
	}
	measured.Start, measured.Finish = first.At, last.At
	measured.Metrics = map[string]float64{"throughput ops/s": (last.Count - first.Count) / last.At.Sub(first.At).Seconds()}
	if err := result.Save(output+".counters.json", rows); err != nil {
		return measured, err
	}
	return measured, nil
}
