// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type svgFrame struct {
	Name     string
	Depth    int
	Parent   int
	Children []int
	Total    int64
}

const svgWidth = 1600
const svgFrameH = 18
const svgMarginX = 10
const svgInnerW = svgWidth - 2*svgMarginX

// ExportSVG reads a .collapsed file and writes a self-contained interactive SVG.
// If a companion "<collapsed>.tl" file exists, a draggable time axis and CPU filter
// are embedded so the flamegraph recomputes live in the browser.
func ExportSVG(collapsedPath, outPath string) error {
	return ExportSVGWithScheme(collapsedPath, outPath, ColorSchemeFire)
}

func ExportSVGWithScheme(collapsedPath, outPath string, scheme ColorScheme) error {
	entries, _, err := ParseCollapsed(collapsedPath)
	if err != nil {
		return err
	}
	var tl *Timeline
	if loaded, tlErr := ReadTimeline(collapsedPath + ".tl"); tlErr == nil && len(loaded.Samples) > 0 {
		tl = loaded
	}
	return buildTimelineSVG(collapsedPath, outPath, entries, tl, scheme)
}

func buildTimelineSVG(srcPath, outPath string, entries map[string]int64, tl *Timeline, scheme ColorScheme) error {
	tree := NewStackTree(context.Background())
	// Sorted iteration for deterministic layout order.
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		frames := cleanFrames(k)
		if len(frames) == 0 {
			continue
		}
		if err := tree.Add(frames, entries[k]); err != nil {
			return err
		}
	}
	tm, err := tree.BuildModel()
	if err != nil {
		return err
	}
	if tm == nil || tm.tree.root() == nil {
		return fmt.Errorf("no stacks found in %s", srcPath)
	}

	root := tm.tree.root()
	// Ensure every stack's full path maps to a node index.
	idxOf := make(map[*Node]int)
	names := make([]string, 0, len(tm.tree))
	parents := make([]int, 0, len(tm.tree))
	depths := make([]int, 0, len(tm.tree))
	for i, n := range tm.tree {
		idxOf[n] = i
		names = append(names, n.Label)
		if n.Parent == nil {
			parents = append(parents, -1)
		} else {
			parents = append(parents, idxOf[n.Parent])
		}
		depths = append(depths, int(n.Level-root.Level))
	}

	maxDepth := 1
	for _, d := range depths {
		if d > maxDepth {
			maxDepth = d
		}
	}

	tlNB := 1
	cpuList := []int{0}
	noTime := true
	if tl != nil && len(tl.Samples) > 0 {
		noTime = false
		tlNB = 200
		cpuList = tl.CPUs()
	}

	// Map each distinct stack in entries to its leaf frame index.

	// Build sparse cells: (frameSlot, cpuIdx, bucket) -> count.
	// frameSlot 0..nf-1 means exact frame i; slot nf+i means "directly on frame i (self/before children)".
	// To keep aggregation exact in JS, we simply credit the exact node index of the deepest matched frame,
	// and roll up through parents; but if a stack ends mid-way at node X, credit node X (its Value includes it).
	// Since every folded stack corresponds to a path in the trie, its exact frame exists in tm.tree unless
	// its weight was 0 (never). So find exact node for full path directly.
	indexByNode := make(map[*Node]int, len(tm.tree))
	for i, n := range tm.tree {
		indexByNode[n] = i
	}
	exactFrameByStack := make(map[string]int, len(entries))
	for stackText := range entries {
		exactFrameByStack[stackText] = exactFrameForStackWithIndex(indexByNode, root, stackText)
	}

	cpuIndex := make(map[int]int)
	for i, c := range cpuList {
		cpuIndex[c] = i
	}

	type cellKey struct{ f, c, b int }
	cellMap := make(map[cellKey]int64)
	if tl != nil {
		// Aggregate tl.Stacks per stack text
		stackTextToID := make([]int, len(tl.Stacks))
		for sid, st := range tl.Stacks {
			if fi, ok := exactFrameByStack[st]; ok {
				stackTextToID[sid] = fi
			} else {
				// Fallback: match by cleaned frames
				fi := exactFrameForStackWithIndex(indexByNode, root, st)
				stackTextToID[sid] = fi
			}
		}
		for _, s := range tl.Samples {
			fi := 0
			if int(s.StackID) < len(stackTextToID) {
				fi = stackTextToID[s.StackID]
			}
			ci := cpuIndex[int(s.CPU)]
			b := 0
			if !noTime {
				b = tl.bucketOf(s.Off, tlNB)
			}
			cellMap[cellKey{fi, ci, b}] += 1
		}
	} else {
		// Static fallback: synthesize cells from entries weights.
		for stackText, w := range entries {
			fi := exactFrameByStack[stackText]
			cellMap[cellKey{fi, 0, 0}] += w
		}
	}

	cells := make([]cellKey, 0, len(cellMap))
	for k := range cellMap {
		cells = append(cells, k)
	}
	sort.Slice(cells, func(i, j int) bool {
		a, b := cells[i], cells[j]
		if a.f != b.f {
			return a.f < b.f
		}
		if a.c != b.c {
			return a.c < b.c
		}
		return a.b < b.b
	})

	// Delta encode cells as base36 strings.
	var encCells strings.Builder
	pf, pc, pb := 0, 0, 0
	for i, c := range cells {
		cnt := cellMap[c]
		vals := [4]int64{int64(c.f - pf), int64(c.c - pc), int64(c.b - pb), cnt}
		if i == 0 {
			vals = [4]int64{int64(c.f), int64(c.c), int64(c.b), cnt}
		}
		pf, pc, pb = c.f, c.c, c.b
		for _, v := range vals {
			encCells.WriteString(strconv.FormatInt(v, 36))
			encCells.WriteByte(' ')
		}
	}

	// Encode parents.
	var encParents strings.Builder
	prev := 0
	for i, p := range parents {
		v := p + 1 // shift by +1 so root (-1) becomes 0
		d := v
		if i > 0 {
			d = v - prev
		}
		prev = v
		encParents.WriteString(strconv.FormatInt(int64(d), 36))
		encParents.WriteByte(' ')
	}

	namesJSON, _ := json.Marshal(names)
	cpusJSON, _ := json.Marshal(cpuList)

	// Layout initial static frames.
	var rects strings.Builder
	// Compute x positions for full range so static render looks great and matches JS relayout.
	cntAll := make([]float64, len(tm.tree))
	for i := range cntAll {
		cntAll[i] = 0
	}
	for _, c := range cells {
		cntAll[c.f] += float64(cellMap[c])
	}
	// Roll up bottom-up (parents precede children in preorder: parent index < child index).
	for i := len(tm.tree) - 1; i > 0; i-- {
		p := parents[i]
		if p >= 0 {
			cntAll[p] += cntAll[i]
		}
	}
	grand := cntAll[0]
	if grand <= 0 {
		grand = 1
	}
	xpos := make([]float64, len(tm.tree))
	cursor := make([]float64, len(tm.tree))
	// Self weight sits at the left edge of each node; children follow immediately after.
	selfW := make([]float64, len(tm.tree))
	for i := range tm.tree {
		selfW[i] = cntAll[i]
	}
	for i, p := range parents {
		if p >= 0 {
			selfW[p] -= cntAll[i]
		}
	}
	for i := range selfW {
		if selfW[i] < 0 {
			selfW[i] = 0
		}
	}
	cursor[0] = selfW[0]
	for i := 1; i < len(tm.tree); i++ {
		p := parents[i]
		if p < 0 {
			continue
		}
		xpos[i] = cursor[p]
		cursor[p] += cntAll[i]
	}

	yTop := 196.0
	histH := 38.0
	histY := 84.0
	tbH := 50.0
	tickY := histY + tbH - 4.0
	detailsY := yTop - 8.0

	// Histogram bars
	var histSVG strings.Builder
	// Per-bucket totals for initial CPU all
	perBucket := make([]float64, tlNB)
	for _, c := range cells {
		perBucket[c.b] += float64(cellMap[c])
	}
	maxB := 1.0
	for _, v := range perBucket {
		if v > maxB {
			maxB = v
		}
	}
	barW := svgInnerW / float64(tlNB)
	for b := 0; b < tlNB; b++ {
		h := (perBucket[b] / maxB) * histH
		if perBucket[b] > 0 && h < 1 {
			h = 1
		}
		x := float64(svgMarginX) + float64(b)*barW
		histSVG.WriteString(fmt.Sprintf("<rect class=\"hbar\" x=\"%.2f\" y=\"%.2f\" width=\"%.2f\" height=\"%.2f\" fill=\"#a0afc8\"/>",
			x, histY+histH-h, math.Max(barW, 1.0), h))
	}

	// CPU buttons
	var cpuSVG strings.Builder
	cpusToShow := cpuList
	if len(cpusToShow) > 40 {
		cpusToShow = cpusToShow[:40]
	}
	for i, c := range cpusToShow {
		cx := float64(svgMarginX) + float64(i)*34
		cpuSVG.WriteString(fmt.Sprintf("<g class=\"cpu-btn\" data-ci=\"%d\" style=\"cursor:pointer\"><rect x=\"%.1f\" y=\"68\" width=\"30\" height=\"18\" rx=\"2\" fill=\"#5dade2\"/><text x=\"%.1f\" y=\"81\" text-anchor=\"middle\" font-size=\"11\" fill=\"white\" pointer-events=\"none\">%d</text></g>",
			i, cx, cx+15, c))
	}

	for i, n := range tm.tree {
		x := svgMarginX + xpos[i]/grand*svgInnerW
		w := cntAll[i] / grand * svgInnerW
		if w < 0.01 {
			w = 0.01
		}
		y := yTop + float64(depths[i])*svgFrameH
		color := barHexColor(scheme, n.Label)
		rects.WriteString(fmt.Sprintf("<g class=\"fnode\" data-i=\"%d\"><title>%s</title><rect x=\"%.2f\" y=\"%.2f\" width=\"%.2f\" height=\"%d\" fill=\"%s\" stroke=\"white\" stroke-width=\"0.4\"/><text x=\"%.2f\" y=\"%.2f\" font-size=\"12\" fill=\"#222\" pointer-events=\"none\">%s</text></g>\n",
			i, escapeXML(n.Label), x, y, w, svgFrameH-1, color, x+3, y+13, escapeXML(shorten(n.Label, int(w/7.2)))))
	}

	graphBottom := yTop + float64(maxDepth+1)*svgFrameH + 8.0
	cpuPanelSVG, cpuBottom := buildCPUPanelSVG(cpuList, graphBottom, noTime)
	svgHeight := int(math.Max(cpuBottom+20, graphBottom+20))
	t0ms := tlStart(tl) / 1000000
	_, tzSec := time.Now().Local().Zone()
	tzName := time.Now().Local().Format("MST")
	metaJSON := fmt.Sprintf(`{"nf":%d,"nb":%d,"t0ms":%d,"span":%d,"noTime":%t,"ncpu":%d,"innerW":%d,"marginX":%d,"histY":%d,"histH":%d,"minW":0.6,"tzSec":%d}`,
		len(tm.tree), tlNB, t0ms, tlSpan(tl), noTime, len(cpuList), int(svgInnerW), svgMarginX, int(histY), int(histH), tzSec)
	subTitleTz := fmt.Sprintf("Drag on timeline to select window (dbl-click resets) | Click frame to zoom | CPU panel is below the flamegraph | Times in %s", tzName)

	svg := svgTemplate
	initStatus := "initializing..."
	if !noTime {
		initStatus = "full window (drag to select)"
	}
	t0Label, t1Label := "", ""
	if !noTime {
		t0Label = time.Unix(0, tlStart(tl)).Format("15:04:05")
		t1Label = time.Unix(0, tlStart(tl)+tlSpan(tl)).Format("15:04:05")
	}
	repl := map[string]string{
		"__SVG_WIDTH__":     strconv.Itoa(svgWidth),
		"__SVG_HEIGHT__":    strconv.Itoa(svgHeight),
		"__SVG_VIEW_H__":    strconv.Itoa(svgHeight),
		"__MARGINX__":       strconv.Itoa(svgMarginX),
		"__RIGHT_X__":       strconv.Itoa(svgWidth - svgMarginX),
		"__INNER_W__":       strconv.FormatInt(svgInnerW, 10),
		"__HIST_Y__":        strconv.FormatInt(int64(histY), 10),
		"__HIST_H__":        strconv.FormatInt(int64(histH), 10),
		"__TB_H__":          strconv.FormatInt(int64(tbH), 10),
		"__TICK_Y__":        strconv.FormatInt(int64(tickY), 10),
		"__DETAILS_Y__":     strconv.FormatInt(int64(detailsY), 10),
		"__T0_LABEL__":      escapeXML(t0Label),
		"__T1_LABEL__":      escapeXML(t1Label),
		"__SUBTITLE__":      escapeXML(subTitleTz),
		"__INIT_STATUS__":   escapeXML(initStatus),
		"__TITLE__":         escapeXML("profile-capture flamegraph - " + filepathBase(srcPath)),
		"__HIST_SVG__":      histSVG.String(),
		"__CPU_PANEL_SVG__": cpuPanelSVG,
		"__RECTS_SVG__":     rects.String(),
		"__META_JSON__":     metaJSON,
		"__NAMES_JSON__":    string(namesJSON),
		"__CPUS_JSON__":     string(cpusJSON),
		"__PARENTS_B36__":   strings.TrimSpace(encParents.String()),
		"__CELLS_B36__":     strings.TrimSpace(encCells.String()),
	}
	for k, v := range repl {
		svg = strings.ReplaceAll(svg, k, v)
	}

	tmp := outPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(svg), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, outPath)
}

func cleanFrames(stackText string) []string {
	parts := strings.Split(stackText, ";")
	out := make([]string, 0, len(parts))
	for _, f := range parts {
		f = strings.TrimSpace(f)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func exactFrameForStackWithIndex(indexByNode map[*Node]int, root *Node, stackText string) int {
	parts := cleanFrames(stackText)
	if len(parts) == 0 || root == nil {
		return 0
	}
	cur := root
	idx := 0
	if parts[0] == cur.Label {
		idx = 1
	}
	for idx < len(parts) {
		found := false
		for _, ch := range cur.Children {
			if ch.Label == parts[idx] {
				cur = ch
				found = true
				break
			}
		}
		if !found {
			break
		}
		idx++
	}
	if fi, ok := indexByNode[cur]; ok {
		return fi
	}
	return 0
}

func tlStart(tl *Timeline) int64 {
	if tl == nil {
		return 0
	}
	return tl.T0
}
func tlSpan(tl *Timeline) int64 {
	if tl == nil {
		return 0
	}
	return tl.span()
}

func escapeXML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

func shorten(s string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	if maxChars <= 3 {
		return string(r[:maxChars])
	}
	return string(r[:maxChars-3]) + "..."
}

func buildCPUPanelSVG(cpus []int, yBase float64, noTime bool) (string, float64) {
	if len(cpus) == 0 || (len(cpus) == 1 && cpus[0] == 0 && noTime) {
		return "", yBase
	}
	labelY := yBase + 20.0
	gridY := labelY + 6.0
	maxCPU := cpus[len(cpus)-1]
	labelNeeds := 24.0
	if maxCPU >= 100 {
		labelNeeds = 25.0
	} else if maxCPU >= 10 {
		labelNeeds = 20.0
	}

	cell := 8.0
	perRow := 1
	labelled := false
	sizes := []float64{24, 22, 20, 18, 16, 14, 12, 10, 8, 6, 4}
	for _, c := range sizes {
		pr := int((float64(svgInnerW) + 1) / (c + 1))
		if pr < 1 {
			continue
		}
		rows := (len(cpus) + pr - 1) / pr
		if rows <= 8 {
			cell = c
			perRow = pr
			labelled = c >= labelNeeds
			break
		}
	}
	rows := (len(cpus) + perRow - 1) / perRow

	var sb strings.Builder
	fmt.Fprintf(&sb, "<g id=\"ext-cpus\"><text x=\"%d\" y=\"%.1f\" font-size=\"11\" fill=\"#444\">CPUs (%d): click to toggle, drag to sweep, double-click to isolate, right-click to solo</text>\n",
		svgMarginX, labelY, len(cpus))

	bx := float64(svgWidth - svgMarginX)
	for _, btn := range []struct{ id, label string }{
		{"ext-cpu-invert", "invert"}, {"ext-cpu-none", "none"}, {"ext-cpu-all", "all"},
	} {
		w := float64(len(btn.label))*12*0.62 + 10
		bx -= w + 4
		fmt.Fprintf(&sb, "<g id=\"%s\" class=\"ext-btn\"><rect x=\"%.1f\" y=\"%.1f\" width=\"%.1f\" height=\"17\" rx=\"2\"/><text x=\"%.1f\" y=\"%.1f\">%s</text></g>\n",
			btn.id, bx, labelY-12, w, bx+w/2, labelY, btn.label)
	}

	sb.WriteString("<g id=\"ext-cpu-grid\">\n")
	for i, cpu := range cpus {
		r := i / perRow
		c := i % perRow
		x := float64(svgMarginX) + float64(c)*(cell+1)
		y := gridY + float64(r)*(cell+1)
		fmt.Fprintf(&sb, "<g class=\"ext-cpu\" data-cpu=\"%d\"><title>CPU %d</title><rect x=\"%.1f\" y=\"%.1f\" width=\"%.1f\" height=\"%.1f\" fill=\"#5dade2\"/>",
			cpu, cpu, x, y, cell, cell)
		if labelled {
			fmt.Fprintf(&sb, "<text x=\"%.1f\" y=\"%.1f\">%d</text>", x+cell/2, y+cell-3, cpu)
		}
		sb.WriteString("</g>\n")
	}
	sb.WriteString("</g></g>\n")
	return sb.String(), gridY + float64(rows)*(cell+1)
}
