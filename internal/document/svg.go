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

package document

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

const (
	baselineColor  = "#196586"
	candidateColor = "#ad4925"
	plotHeight     = 146.0
)

//go:embed fonts/InterVariable.woff2
var interFont []byte

//go:embed fonts/OFL.txt
var interLicense string

var interStyle = "<metadata>" + xmlText(interLicense) + "</metadata>\n" +
	"<style>@font-face{font-family:Inter;src:url(data:font/woff2;base64," + base64.StdEncoding.EncodeToString(interFont) +
	") format('woff2');font-weight:100 900}text{font-family:Inter,sans-serif}</style>\n"

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // A bytes.Buffer write cannot fail.
	return b.String()
}

func svgLabel(b *bytes.Buffer, x, y float64, anchor string, size int, value string) {
	fmt.Fprintf(b, "<text x=\"%.2f\" y=\"%.2f\" text-anchor=\"%s\" font-size=\"%d\">%s</text>\n",
		x, y, anchor, size, xmlText(value))
}

func (s *logScale) fraction(exponent float64) float64 {
	return (exponent - float64(s.minExponent)) / float64(s.maxExponent-s.minExponent)
}

func (c *chart) yFraction(value float64) float64 {
	if c.logScale != nil {
		return c.logScale.fraction(math.Log10(value))
	}
	return (value - c.yMin) / (c.yMax - c.yMin)
}

func (c *chart) yAxisLabel() string {
	if c.logScale != nil {
		return c.yLabel + " · Log scale"
	}
	return c.yLabel
}

func drawAxes(b *bytes.Buffer, c *chart, left, top, width float64) {
	svgLabel(b, left+width/2, top-14, "middle", 14, c.yAxisLabel())
	gridLine := func(fraction float64, label string) {
		y := top + plotHeight*(1-fraction)
		fmt.Fprintf(b, "<path d=\"M%.2f %.2f h%.2f\" stroke=\"#d7e0e5\"/>\n", left, y, width)
		svgLabel(b, left-7, y+4, "end", 11, label)
	}
	if s := c.logScale; s != nil {
		span := s.maxExponent - s.minExponent
		intervals := min(span, 6)
		for i := 0; i <= intervals; i++ {
			exponent := s.minExponent + i*span/intervals
			label := "1e" + strconv.Itoa(exponent)
			if exponent >= -4 && exponent <= 5 {
				label = strconv.FormatFloat(math.Pow10(exponent), 'f', -1, 64)
			}
			gridLine(s.fraction(float64(exponent)), label)
		}
	} else {
		for i := range 5 {
			fraction := float64(i) / 4
			value := c.yMin*(1-fraction) + c.yMax*fraction
			label := strconv.FormatFloat(value, 'g', 4, 64)
			if math.Abs(value) >= 1000 && math.Abs(value) < 1e7 {
				label = strconv.FormatFloat(value, 'f', 0, 64)
			}
			gridLine(fraction, label)
		}
	}
	svgLabel(b, left+width/2, top+plotHeight+40, "middle", 12, c.xLabel)
}

func drawPair(b *bytes.Buffer, c *chart, p pairedPoint, tick, workload string, x, top float64) (float64, float64) {
	yBase := top + plotHeight*(1-c.yFraction(p.baseline))
	yCandidate := top + plotHeight*(1-c.yFraction(p.candidate))
	description := fmt.Sprintf("Case %d · %s · %s %s · %d paired rounds", p.caseNumber, workload, c.xLabel, tick, p.validPairCount)
	fmt.Fprintf(b, "<circle cx=\"%.2f\" cy=\"%.2f\" r=\"4.4\" fill=\"white\" stroke=\"%s\" stroke-width=\"2\"><title>%s</title></circle>\n",
		x, yBase, baselineColor, xmlText(fmt.Sprintf("%s · %s %g %s", description, c.baselineLabel, p.baseline, c.unit)))
	fmt.Fprintf(b, "<rect x=\"%.2f\" y=\"%.2f\" width=\"5\" height=\"5\" fill=\"%s\"><title>%s</title></rect>\n",
		x-2.5, yCandidate-2.5, candidateColor, xmlText(fmt.Sprintf("%s · %s %g %s", description, c.candidateLabel, p.candidate, c.unit)))
	return yBase, yCandidate
}

func drawSeries(b *bytes.Buffer, c *chart, panel *chartPanel, left, top, width float64) {
	first, last := c.xTicks[0].position, c.xTicks[len(c.xTicks)-1].position
	var baselinePath, candidatePath strings.Builder
	command := "M"
	lastLabelX := math.Inf(-1)
	labelSpacing := 0.0
	for _, tick := range c.xTicks {
		labelSpacing = max(labelSpacing, float64(len(tick.label))*7+10)
	}
	for i, tick := range c.xTicks {
		x := left + width/2
		if last != first {
			x = left + width*float64(tick.position-first)/float64(last-first)
		}
		// Reserve room for the final label on dense or unevenly spaced axes.
		if i == len(c.xTicks)-1 || x-lastLabelX >= labelSpacing && left+width-x >= labelSpacing {
			svgLabel(b, x, top+plotHeight+19, "middle", 12, tick.label)
			lastLabelX = x
		}

		p := panel.points[i]
		if p.validPairCount == 0 {
			command = "M"
			fmt.Fprintf(b, "<g><title>%s</title><path d=\"M%.2f %.2f v4\" stroke=\"#788993\"/></g>\n",
				xmlText(tick.label+" · "+p.missingReason), x, top+plotHeight)
			continue
		}

		yBase, yCandidate := drawPair(b, c, p, tick.label, panel.title, x, top)
		fmt.Fprintf(&baselinePath, "%s%.2f %.2f ", command, x, yBase)
		fmt.Fprintf(&candidatePath, "%s%.2f %.2f ", command, x, yCandidate)
		command = "L"
	}
	fmt.Fprintf(b, "<g fill=\"none\" stroke-width=\"1.7\" pointer-events=\"none\"><path stroke=\"%s\" d=\"%s\"/><path stroke=\"%s\" stroke-dasharray=\"5 4\" d=\"%s\"/></g>\n",
		baselineColor, baselinePath.String(), candidateColor, candidatePath.String())
}

// Place individual workloads inside their measured tick. The lateral offset
// separates overlapping pairs and does not represent another parameter value.
func drawObservations(b *bytes.Buffer, c *chart, left, top, width float64) {
	binWidth := width / float64(len(c.xTicks))
	for i, tick := range c.xTicks {
		binLeft := left + float64(i)*binWidth
		svgLabel(b, binLeft+binWidth/2, top+plotHeight+19, "middle", 12, tick.label)
		if i > 0 {
			fmt.Fprintf(b, "<path d=\"M%.2f %.2f v%.2f\" stroke=\"#d7e0e5\" stroke-dasharray=\"2 3\"/>\n", binLeft, top, plotHeight)
		}

		var workloads []*chartPanel
		for j := range c.panels {
			if c.panels[j].points[i].validPairCount > 0 {
				workloads = append(workloads, &c.panels[j])
			}
		}
		for j, panel := range workloads {
			offset := (float64(j)+0.5)/float64(len(workloads)) - 0.5
			x := binLeft + binWidth*(0.5+0.85*offset)
			drawPair(b, c, panel.points[i], tick.label, panel.title, x, top)
		}
	}
}

type workloadRow struct {
	title        string
	panels       []*chartPanel
	observations bool
}

// Match rows by fixed workload conditions. A missing metric leaves an empty
// cell. Observations with no controlled sweep share a separate row.
func workloadRows(columns chartView) []workloadRow {
	var rows []workloadRow
	rowIndex := make(map[string]int)
	hasObservations := false
	for col := range columns {
		if columns[col].pointsOnly {
			hasObservations = true
			continue
		}
		for i := range columns[col].panels {
			panel := &columns[col].panels[i]
			row, found := rowIndex[panel.key]
			if !found {
				row = len(rows)
				rowIndex[panel.key] = row
				rows = append(rows, workloadRow{
					title:  panel.title,
					panels: make([]*chartPanel, len(columns)),
				})
			}
			rows[row].panels[col] = panel
		}
	}
	if hasObservations {
		rows = append(rows, workloadRow{
			title:        "One setting per workload. Marker pairs are offset within each tick.",
			observations: true,
		})
	}
	return rows
}

func writeSVG(w io.Writer, title, legendNote string, figure chartFigure) error {
	const sectionHeight, rowHeight = 48, 258
	headerHeight := 92
	if legendNote != "" {
		headerHeight += 18
	}
	sections := make([][]workloadRow, len(figure))
	columnCount, height := 0, headerHeight
	for i, view := range figure {
		sections[i] = workloadRows(view)
		height += sectionHeight + len(sections[i])*rowHeight
		columnCount = max(columnCount, len(view))
	}
	width := max(680, columnCount*392)
	center := float64(width) / 2
	var b bytes.Buffer
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" lang=\"en\" width=\"%d\" height=\"%d\" viewBox=\"0 0 %d %d\" role=\"img\">\n<title>%s</title>\n",
		width, height, width, height, xmlText(title))
	b.WriteString(interStyle)
	fmt.Fprintln(&b, "<rect width=\"100%\" height=\"100%\" fill=\"#fff\"/><g font-family=\"sans-serif\" fill=\"#253b48\">")
	svgLabel(&b, center, 35, "middle", 23, title)
	fmt.Fprintf(&b, "<path d=\"M%.2f 62 h32\" stroke=\"%s\" stroke-width=\"2\"/><circle cx=\"%.2f\" cy=\"62\" r=\"4.4\" fill=\"white\" stroke=\"%s\" stroke-width=\"2\"/>\n", center-175, baselineColor, center-159, baselineColor)
	fmt.Fprintf(&b, "<path d=\"M%.2f 62 h32\" stroke=\"%s\" stroke-width=\"2\" stroke-dasharray=\"5 4\"/><rect x=\"%.2f\" y=\"59.5\" width=\"5\" height=\"5\" fill=\"%s\"/>\n", center+18, candidateColor, center+31.5, candidateColor)
	svgLabel(&b, center-135, 67, "start", 14, figure[0][0].baselineLabel)
	svgLabel(&b, center+58, 67, "start", 14, figure[0][0].candidateLabel)
	if legendNote != "" {
		svgLabel(&b, center, 90, "middle", 12, legendNote)
	}

	y := float64(headerHeight)
	for i, view := range figure {
		axis := view[0].xLabel
		fmt.Fprintf(&b, "<g data-axis=\"%s\"><rect x=\"12\" y=\"%.2f\" width=\"%d\" height=\"42\" fill=\"#edf3f6\"/>\n", xmlText(axis), y, width-24)
		svgLabel(&b, center, y+27, "middle", 18, axis)
		y += sectionHeight
		cellWidth := float64(width) / float64(len(view))
		for _, row := range sections[i] {
			size := 17
			if row.observations {
				size = 13
			}
			svgLabel(&b, center, y+24, "middle", size, row.title)
			for col := range view {
				c := &view[col]
				left, top, plotWidth := float64(col)*cellWidth+65, y+63, cellWidth-95
				switch {
				case row.observations && c.pointsOnly:
					drawAxes(&b, c, left, top, plotWidth)
					drawObservations(&b, c, left, top, plotWidth)
				case !row.observations && row.panels[col] != nil:
					drawAxes(&b, c, left, top, plotWidth)
					drawSeries(&b, c, row.panels[col], left, top, plotWidth)
				default:
					svgLabel(&b, left+plotWidth/2, top-14, "middle", 14, c.yAxisLabel())
					svgLabel(&b, left+plotWidth/2, top+plotHeight/2, "middle", 13, "—")
				}
			}
			y += rowHeight
		}
		fmt.Fprintln(&b, "</g>")
	}
	fmt.Fprintln(&b, "</g></svg>")
	_, err := w.Write(b.Bytes())
	return err
}
