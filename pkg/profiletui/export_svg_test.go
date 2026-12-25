// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildCPUColumnsSVGNeverOverflowsHorizontally(t *testing.T) {
	for _, n := range []int{1, 4, 16, 32, 43, 44, 64, 65, 96, 128, 256, 512, 1024} {
		svg, panelH := buildCPUColumnsSVG(cpusRange(n), false)
		require.Greater(t, panelH, 0.0)

		rectRe := regexp.MustCompile(`<rect x="([0-9.]+)" y="([0-9.]+)" width="([0-9.]+)" height="15"`)
		matches := rectRe.FindAllStringSubmatch(svg, -1)
		require.Len(t, matches, n, "expected all %d CPU cells to be rendered", n)

		maxRight := 0.0
		maxBottom := 0.0
		for _, m := range matches {
			x, _ := strconv.ParseFloat(m[1], 64)
			y, _ := strconv.ParseFloat(m[2], 64)
			w, _ := strconv.ParseFloat(m[3], 64)
			if x+w > maxRight {
				maxRight = x + w
			}
			if y+15 > maxBottom {
				maxBottom = y + 15
			}
		}
		innerRight := float64(svgMarginX + svgInnerW)
		assert.LessOrEqual(t, maxRight, innerRight+0.05,
			"n=%d: rightmost CPU cell %.2f exceeds inner right edge %.2f", n, maxRight, innerRight)
		assert.LessOrEqual(t, maxBottom, panelH-2.0,
			"n=%d: bottommost CPU cell row %.2f exceeds CPU panel content height (panelH=%.2f)", n, maxBottom, panelH)
	}
}

func TestExportSVGBottomClearanceAndFoldControls(t *testing.T) {
	dir := t.TempDir()
	collapsed := filepath.Join(dir, "deep.collapsed")

	var lines []string
	// Create deep stacks (80 levels) across many CPUs
	frames := make([]string, 80)
	for d := range frames {
		frames[d] = fmt.Sprintf("func_level_%d", d)
	}
	st := strings.Join(frames, ";")
	lines = append(lines, st+" 100")
	require.NoError(t, os.WriteFile(collapsed, []byte(strings.Join(lines, "\n")+"\n"), 0644))

	tl := &Timeline{T0: 1000000000, T1: 2000000000}
	for cpu := 0; cpu < 128; cpu++ {
		sid := len(tl.Stacks)
		tl.Stacks = append(tl.Stacks, st)
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(cpu) * 1000000, CPU: int32(cpu), StackID: uint32(sid)})
	}
	require.NoError(t, WriteTimeline(collapsed+".tl", tl))

	outSVG := filepath.Join(dir, "out.svg")
	require.NoError(t, ExportSVG(collapsed, outSVG))

	data, err := os.ReadFile(outSVG)
	require.NoError(t, err)
	s := string(data)

	// Fold button and group wiring exist.
	assert.Contains(t, s, `id="ext-cpu-fold"`)
	assert.Contains(t, s, `id="ext-cpu-fold-label"`)
	assert.Contains(t, s, `id="cpu-cells-group"`)
	assert.NotContains(t, s, "__TL_BG_H__")
	assert.NotContains(t, s, "__") // no unreplaced template placeholders

	// Static SVG height leaves enough room below the lowest flamegraph frame for the pinned dock
	// so the bottom of the flamegraph is never permanently hidden behind the CPU/time panel.
	vbRe := regexp.MustCompile(`viewBox="0 0 1600 (\d+)"`)
	m := vbRe.FindStringSubmatch(s)
	require.Len(t, m, 2)
	vh, _ := strconv.Atoi(m[1])
	assert.Greater(t, vh, 1000, "SVG canvas should reserve dock clearance space at the bottom")
}

func cpusRange(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
