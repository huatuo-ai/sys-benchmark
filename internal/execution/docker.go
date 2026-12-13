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

package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

const runLabel = "huatuo-benchmark.run"

type Executor struct {
	Archive      *measurement.Archive
	Round        int
	Group        string
	Raw          string
	Network      string
	sequence     int
	ImageConfigs map[string]Image
}

// Image is the inspected local image configuration, before any container starts.
type Image struct {
	ID           string
	Os           string
	Architecture string
	RepoDigests  []string
	Config       struct {
		Entrypoint []string
		Cmd        []string
	}
}

type Instance struct {
	ID       string
	Name     string
	Program  config.Program
	IP       string
	Identity host.Process
	Raw      string
	resource int
	engine   *Executor
}

func (e *Executor) execute(ctx context.Context, args []string, output string) ([]byte, error) {
	if err := e.Archive.AddCommand(e.Round, e.Group, append([]string{"docker"}, args...)); err != nil {
		return nil, err
	}
	e.sequence++
	dir := e.Raw
	if dir == "" {
		dir = filepath.Join(e.Archive.Dir, "raw", "docker")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if output == "" {
		output = filepath.Join(dir, fmt.Sprintf("docker-%04d.log", len(e.Archive.Manifest.Commands)))
	}
	log, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	index := len(e.Archive.Manifest.Commands) - 1
	entry := &e.Archive.Manifest.Commands[index]
	entry.Directory, err = os.Getwd()
	if err != nil {
		return nil, err
	}
	for _, resource := range e.Archive.Manifest.Owned {
		if resource.Kind != "container" {
			continue
		}
		matched := false
		for _, arg := range args {
			matched = matched || arg == resource.Name || resource.ID != "" && arg == resource.ID
		}
		if !matched {
			continue
		}
		for _, p := range e.Archive.Manifest.Plan.Programs {
			if p.Name == resource.Program {
				entry.Program, entry.Load = p.Name, p.Load
				break
			}
		}
		break
	}
	entry.Started = time.Now()
	entry.Stdout = output
	entry.Stderr = output
	if err = measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest); err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	var stdout io.Writer = &buffer
	if len(args) > 0 && args[0] == "logs" {
		stdout = log
	}
	code, err := Run(ctx, append([]string{"docker"}, args...), stdout, log)
	if buffer.Len() > 0 {
		if _, writeErr := log.Write(buffer.Bytes()); writeErr != nil {
			err = errors.Join(err, writeErr)
		}
	}
	entry = &e.Archive.Manifest.Commands[index]
	entry.Finished = time.Now()
	entry.ExitCode = &code
	saveErr := measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest)
	if err != nil {
		stderr, _ := os.ReadFile(output)
		if len(stderr) > 4096 {
			stderr = stderr[len(stderr)-4096:]
		}
		return buffer.Bytes(), errors.Join(fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(stderr))), saveErr)
	}
	return buffer.Bytes(), saveErr
}

func (e *Executor) Preflight(ctx context.Context, programs []config.Program) error {
	e.ImageConfigs = make(map[string]Image)
	if e.Archive.Manifest.Images == nil {
		e.Archive.Manifest.Images = map[string]string{}
	}
	hasDocker := false
	for _, p := range programs {
		if p.Tool == "docker" {
			hasDocker = true
		}
	}
	if !hasDocker {
		return nil
	}
	endpoint := os.Getenv("DOCKER_HOST")
	if endpoint == "" {
		data, err := e.execute(ctx, []string{"context", "inspect", "--format", "{{json .Endpoints.docker.Host}}"}, "")
		if err != nil {
			return err
		}
		if err = json.Unmarshal(bytes.TrimSpace(data), &endpoint); err != nil {
			return fmt.Errorf("read docker endpoint: %w", err)
		}
	}
	if !strings.HasPrefix(endpoint, "unix://") {
		return fmt.Errorf("profiling requires a local docker unix socket, got %s", endpoint)
	}
	data, err := e.execute(ctx, []string{"info", "--format", "{{json .}}"}, "")
	if err != nil {
		return err
	}
	var info struct {
		OSType        string
		Architecture  string
		DockerRootDir string
		ID            string
	}
	if err = json.Unmarshal(data, &info); err != nil {
		return err
	}
	if info.OSType != "linux" || runtime.GOOS != "linux" {
		return fmt.Errorf("docker benchmarks require native linux")
	}
	e.Archive.Manifest.Software["Docker daemon"] = info.ID + " / " + info.Architecture
	for _, p := range programs {
		if p.Tool != "docker" {
			continue
		}
		if _, ok := e.Archive.Manifest.Images[p.Image]; ok {
			continue
		}
		data, err = e.execute(ctx, []string{"image", "inspect", p.Image}, "")
		if err != nil {
			return fmt.Errorf("missing local image %s; run scripts/pull_images.sh: %w", p.Image, err)
		}
		var images []Image
		if err = json.Unmarshal(data, &images); err != nil || len(images) != 1 {
			return fmt.Errorf("invalid docker image inspection for %s", p.Image)
		}
		image := images[0]
		if image.Os != "linux" || image.Architecture != runtime.GOARCH {
			return fmt.Errorf("image %s has platform %s/%s; require linux/%s", p.Image, image.Os, image.Architecture, runtime.GOARCH)
		}
		if !strings.HasPrefix(image.ID, "sha256:") {
			return fmt.Errorf("invalid docker image id %s", image.ID)
		}
		e.Archive.Manifest.Images[p.Image] = image.ID
		e.ImageConfigs[p.Image] = image
		e.Archive.Manifest.Software[p.Image+" digests"] = strings.Join(image.RepoDigests, ",")
	}
	return measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest)
}

// Resource names also identify archived Docker logs. Each retest needs
// distinct names even after the previous containers have been released.
func (e *Executor) resourceName(program string) string {
	prefix := fmt.Sprintf("hb-%s-c%d", e.Archive.Manifest.ID, e.Archive.Case)
	if e.Archive.Attempt != "" {
		prefix += "-retest" + filepath.Base(e.Archive.Attempt)
	}
	return fmt.Sprintf("%s-r%d-%s-%s", prefix, e.Round, e.Group, program)
}

func (e *Executor) CreateNetwork(ctx context.Context) error {
	name := e.resourceName("net")
	index := len(e.Archive.Manifest.Owned)
	e.Archive.Manifest.Owned = append(e.Archive.Manifest.Owned, measurement.Resource{
		Kind:  "network",
		Name:  name,
		State: "planned",
	})
	if err := measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest); err != nil {
		return err
	}
	data, err := e.execute(ctx, []string{"network", "create", "--label", runLabel + "=" + e.Archive.Manifest.ID, name}, "")
	if err != nil {
		return err
	}
	e.Network = name
	e.Archive.Manifest.Owned[index].ID = strings.TrimSpace(string(data))
	e.Archive.Manifest.Owned[index].State = "created"
	return measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest)
}

func (e *Executor) Create(ctx context.Context, p config.Program, variables map[string]string, raw string) (*Instance, error) {
	if p.Load == config.LoadFactor && e.Group == "baseline" {
		return nil, fmt.Errorf("factor %s cannot execute in baseline", p.Name)
	}
	image, ok := e.Archive.Manifest.Images[p.Image]
	if !ok {
		return nil, fmt.Errorf("image %s was not verified before measurement", p.Image)
	}
	name := e.resourceName(p.Name)
	if err := os.MkdirAll(raw, 0700); err != nil {
		return nil, err
	}
	cpu, err := host.CPUSet(p.CPUs)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(variables)+2)
	for k, v := range variables {
		values[k] = v
	}
	values["raw_dir"] = raw
	values["program_cpus"] = cpu
	work, ok := values["runtime_dir"]
	if !ok {
		return nil, fmt.Errorf("container runtime_dir is required")
	}
	if err = os.MkdirAll(work, 0700); err != nil {
		return nil, err
	}
	args := []string{"create", "--pull=never", "--name", name, "--label", runLabel + "=" + e.Archive.Manifest.ID, "--label", "huatuo-benchmark.program=" + p.Name, "--volume", work + ":/work", "--volume", raw + ":/results", "--cpuset-cpus", cpu}
	if e.Network != "" {
		args = append(args, "--network", e.Network, "--network-alias", p.Name)
	}
	args = append(args, image)
	if p.Command != "" {
		value, err := config.Render(p.Command, values)
		if err != nil {
			return nil, err
		}
		args = append(args, value)
	}
	for _, arg := range p.Args {
		value, err := config.Render(arg, values)
		if err != nil {
			return nil, err
		}
		args = append(args, value)
	}
	index := len(e.Archive.Manifest.Owned)
	e.Archive.Manifest.Owned = append(e.Archive.Manifest.Owned, measurement.Resource{
		Kind:    "container",
		Name:    name,
		Program: p.Name,
		State:   "planned",
	})
	if err = measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest); err != nil {
		return nil, err
	}
	data, err := e.execute(ctx, args, "")
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(string(data))
	if len(id) != 64 {
		return nil, fmt.Errorf("invalid created container id %q", id)
	}
	e.Archive.Manifest.Owned[index].ID = id
	e.Archive.Manifest.Owned[index].State = "created"
	if err = measurement.Save(filepath.Join(e.Archive.Dir, "manifest.json"), e.Archive.Manifest); err != nil {
		return nil, err
	}
	return &Instance{
		ID:       id,
		Name:     name,
		Program:  p,
		Raw:      raw,
		resource: index,
		engine:   e,
	}, nil
}

func (c *Instance) Start(ctx context.Context) error {
	if _, err := c.engine.execute(ctx, []string{"start", c.ID}, ""); err != nil {
		return err
	}
	data, err := c.engine.execute(ctx, []string{"inspect", c.ID}, "")
	if err != nil {
		return err
	}
	var objects []struct {
		State struct {
			PID      int
			Running  bool
			ExitCode int
			Error    string
		}
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	if err = json.Unmarshal(data, &objects); err != nil || len(objects) != 1 {
		return fmt.Errorf("invalid container inspection for %s", c.ID)
	}
	object := objects[0]
	if object.State.Running {
		c.Identity, err = host.ReadProcess(object.State.PID)
		if err != nil {
			return err
		}
		membership, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(c.Identity.PID), "cgroup"))
		if err != nil || !strings.Contains(string(membership), c.ID) {
			return fmt.Errorf("container %s PID %d is not visible in this host namespace", c.Program.Name, c.Identity.PID)
		}
		for _, network := range object.NetworkSettings.Networks {
			c.IP = network.IPAddress
		}
	} else if object.State.ExitCode != 0 {
		return fmt.Errorf("container %s exited: %s (code %d)", c.Program.Name, object.State.Error, object.State.ExitCode)
	}
	c.engine.Archive.Manifest.Owned[c.resource].State = "running"
	return measurement.Save(filepath.Join(c.engine.Archive.Dir, "manifest.json"), c.engine.Archive.Manifest)
}

func (c *Instance) Wait(ctx context.Context) error {
	data, err := c.engine.execute(ctx, []string{"wait", c.ID}, "")
	if err != nil {
		return err
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return fmt.Errorf("invalid container exit code: %s", data)
	}
	if code != 0 {
		return fmt.Errorf("program %s exited with code %d", c.Program.Name, code)
	}
	return nil
}

func (c *Instance) Stop(ctx context.Context) error {
	if c.engine.Archive.Manifest.Owned[c.resource].State == "released" {
		return nil
	}
	_, stopErr := c.engine.execute(ctx, []string{"stop", "--timeout", "15", c.ID}, "")
	_, logErr := c.engine.execute(ctx, []string{"logs", "--timestamps", c.ID}, filepath.Join(c.Raw, c.Program.Name+".log"))
	_, removeErr := c.engine.execute(ctx, []string{"rm", "--volumes", c.ID}, "")
	if removeErr == nil {
		c.engine.Archive.Manifest.Owned[c.resource].State = "released"
	}
	return errors.Join(stopErr, logErr, removeErr, measurement.Save(filepath.Join(c.engine.Archive.Dir, "manifest.json"), c.engine.Archive.Manifest))
}

// Exec runs a native image command in an already owned container and archives
// its exact argv. It does not create a second, untracked service lifecycle.
func (c *Instance) Exec(ctx context.Context, args ...string) ([]byte, error) {
	if c.engine.Archive.Manifest.Owned[c.resource].State != "running" {
		return nil, fmt.Errorf("container %s is not running", c.Name)
	}
	return c.engine.execute(ctx, append([]string{"exec", c.ID}, args...), "")
}

func CleanupContainers(ctx context.Context, rec *measurement.Archive) error {
	if rec.Manifest.Directory != "" && rec.Manifest.Directory != rec.Dir {
		return fmt.Errorf("copied archive does not own container resources")
	}
	engine := &Executor{
		Archive: rec,
		Raw:     filepath.Join(rec.Dir, "raw", "recovery"),
	}
	var failures []error
	for i := len(rec.Manifest.Owned) - 1; i >= 0; i-- {
		resource := &rec.Manifest.Owned[i]
		if resource.State == "released" || (resource.Kind != "container" && resource.Kind != "network") {
			continue
		}
		if !strings.HasPrefix(resource.Name, "hb-"+rec.Manifest.ID+"-") {
			failures = append(failures, fmt.Errorf("unexpected resource name %q", resource.Name))
			continue
		}
		ref := resource.ID
		if ref == "" {
			ref = resource.Name
		}
		args := []string{"inspect", ref}
		if resource.Kind == "network" {
			args = []string{"network", "inspect", ref}
		}
		data, err := engine.execute(ctx, args, "")
		if err != nil {
			if strings.Contains(err.Error(), "No such") || strings.Contains(err.Error(), "not found") {
				resource.State = "released"
				continue
			}
			failures = append(failures, err)
			continue
		}
		var objects []struct {
			Name   string
			Labels map[string]string
			Config struct{ Labels map[string]string }
		}
		if err = json.Unmarshal(data, &objects); err != nil || len(objects) != 1 {
			failures = append(failures, fmt.Errorf("invalid owned resource inspection"))
			continue
		}
		labels := objects[0].Labels
		if resource.Kind == "container" {
			labels = objects[0].Config.Labels
		}
		if labels[runLabel] != rec.Manifest.ID || strings.TrimPrefix(objects[0].Name, "/") != resource.Name {
			failures = append(failures, fmt.Errorf("resource %s ownership mismatch", resource.Name))
			continue
		}
		if resource.Kind == "container" {
			if _, err = engine.execute(ctx, []string{"stop", "--timeout", "15", ref}, ""); err != nil {
				failures = append(failures, err)
				continue
			}
			if _, err = engine.execute(ctx, []string{"logs", "--timestamps", ref}, filepath.Join(engine.Raw, resource.Name+".log")); err != nil {
				failures = append(failures, err)
			}
			_, err = engine.execute(ctx, []string{"rm", "--volumes", ref}, "")
		} else {
			_, err = engine.execute(ctx, []string{"network", "rm", ref}, "")
		}
		if err != nil {
			failures = append(failures, err)
		} else {
			resource.State = "released"
		}
	}
	return errors.Join(append(failures, measurement.Save(filepath.Join(rec.Dir, "manifest.json"), rec.Manifest))...)
}
