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

package impact

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"gopkg.in/yaml.v3"
)

type publicationMode uint8

const (
	previewMarkdown publicationMode = iota
	publishCharts
)

func atomicWrite(path string, content []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())

	_, writeErr := f.Write(content)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}

	return os.Rename(f.Name(), path)
}

func writeAsset(dir, extension string, content []byte, mode publicationMode) (string, error) {
	digest := sha256.Sum256(content)
	name := fmt.Sprintf("charts/%x.%s", digest[:16], extension)
	path := filepath.Join(dir, name)
	if mode == previewMarkdown {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("invalid chart asset %s", name)
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", err
		}
		if err := atomicWrite(path, content); err != nil {
			return "", err
		}
	}

	return name, nil
}

func chartGallery(dir string, rules *chartRules, figures []chartFigure, notes []string, mode publicationMode) (string, error) {
	var b strings.Builder
	if len(figures)+len(notes) > 0 {
		b.WriteString("\n### 性能对比图\n\n")
	}

	for _, figure := range figures {
		var svg bytes.Buffer
		if err := writeSVG(&svg, rules.figureTitle, rules.legendNote, figure); err != nil {
			return "", err
		}
		name, err := writeAsset(dir, "svg", svg.Bytes(), mode)
		if err != nil {
			return "", err
		}

		var axes []string
		for _, view := range figure {
			axes = append(axes, view[0].xLabel)
		}
		label := rules.figureTitle + " by " + strings.Join(axes, ", ")
		if len(figure) == 1 && len(figure[0]) == 1 {
			c := &figure[0][0]
			label += " - " + c.title
			if len(c.panels) == 1 {
				label += " - " + c.panels[0].title
			}
		}
		label = strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ").Replace(label)
		fmt.Fprintf(&b, "![%s](%s)\n\n", label, name)
	}
	for _, note := range notes {
		fmt.Fprintf(&b, "\n%s\n", cell(note))
	}

	return b.String(), nil
}

func compose(archiveDir, outputDir string, override *config.ChartConfig, mode publicationMode) ([]byte, error) {
	var m result.Manifest
	var s result.Summary
	if err := result.Load(filepath.Join(archiveDir, "manifest.json"), &m); err != nil {
		return nil, err
	}
	if err := result.Load(filepath.Join(archiveDir, "result.json"), &s); err != nil {
		return nil, err
	}
	if (m.Schema != 1 && m.Schema != 2 && m.Schema != result.SchemaVersion) || s.Schema != m.Schema || s.ID != m.ID {
		return nil, fmt.Errorf("incompatible or mismatched report archive")
	}

	data, err := buildRunComparison(&m, &s)
	if err != nil {
		return nil, err
	}
	archiveRoot, err := filepath.Rel(outputDir, archiveDir)
	if err != nil {
		return nil, err
	}
	archiveLink := func(name string) string {
		path := filepath.ToSlash(filepath.Join(archiveRoot, name))
		if strings.HasSuffix(name, "/") {
			path += "/"
		}
		return (&url.URL{Path: path}).EscapedPath()
	}

	rules, err := rulesForScenario(m.Plan.Name)
	if err != nil {
		return nil, err
	}
	if m.Plan.Name == "iotracing" && m.Resources["fio_job_bytes"] != "" {
		size, err := config.ParseBlockBytes(m.Resources["fio_job_bytes"])
		if err != nil {
			return nil, err
		}
		rules.legendNote += " File size: " + formatBlockBytes(size) + " per job."
	}
	var gallery string
	requested := override
	var archived *config.ChartConfigSnapshot
	if override == nil {
		archived, err = config.LoadChartSnapshot(filepath.Join(archiveDir, "charts.yaml"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if archived != nil {
			requested = &archived.ChartConfig
		}
	}

	if mode == publishCharts || archived != nil {
		snapshot, err := ResolveCharts(&m.Plan, requested)
		if err != nil {
			return nil, err
		}
		if archived != nil {
			snapshot.UserSpecified = archived.UserSpecified
		}

		charts, notes, err := buildCharts(&rules, data, &snapshot)
		if err != nil {
			return nil, err
		}
		gallery, err = chartGallery(outputDir, &rules, charts, notes, mode)
		if err != nil {
			return nil, err
		}

		content, err := yaml.Marshal(snapshot)
		if err != nil {
			return nil, err
		}
		if archiveRoot != "." {
			_, err = writeAsset(outputDir, "yaml", content, mode)
		} else if mode == publishCharts && archived == nil {
			err = atomicWrite(filepath.Join(outputDir, "charts.yaml"), content)
		}
		if err != nil {
			return nil, err
		}
	}

	var markdown bytes.Buffer
	writeMarkdown(&markdown, &m, &s, data, &rules, gallery, archiveLink)
	return markdown.Bytes(), nil
}

func Render(dir string, w io.Writer) error {
	content, err := compose(dir, dir, nil, previewMarkdown)
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}

func Save(archiveDir, outputDir string, override *config.ChartConfig) error {
	archiveDir, err := filepath.Abs(archiveDir)
	if err != nil {
		return err
	}
	outputDir, err = filepath.Abs(outputDir)
	if err != nil {
		return err
	}
	archiveInfo, err := os.Stat(archiveDir)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(outputDir, 0700); err != nil {
		return err
	}
	outputInfo, err := os.Stat(outputDir)
	if err != nil {
		return err
	}
	if os.SameFile(archiveInfo, outputInfo) {
		if override != nil {
			return fmt.Errorf("custom chart export requires a directory separate from the run archive")
		}
		outputDir = archiveDir
	}

	content, err := compose(archiveDir, outputDir, override, publishCharts)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(outputDir, "report.md"), content)
}
