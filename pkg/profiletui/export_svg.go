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
	return ExportSVGWithScheme(collapsedPath, outPath, ColorSchemeGrafana)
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
	// Compute selfW per node: count credited directly to node minus nothing (cntAll[i] here is rolled up;
	// exact self weight of node = sum of cells whose frame == i, because cells are attributed to exact leaf frame).
	selfW := make([]float64, len(tm.tree))
	for _, c := range cells {
		selfW[c.f] += float64(cellMap[c])
	}
	xpos := make([]float64, len(tm.tree))
	widths := make([]float64, len(tm.tree))
	// Recursive layout matching TUI renderFlamegraph() and JS layoutNode().
	var layoutFn func(n int, left, width float64, depth int)
	layoutFn = func(n int, left, width float64, depth int) {
		xpos[n] = left
		widths[n] = width
		// children of n are already sorted alphabetically in tm.tree (preorder).
		// Collect direct children indices:
		kids := []int{}
		for j := n + 1; j < len(tm.tree); j++ {
			p := parents[j]
			if p == n {
				kids = append(kids, j)
			} else if p < n && p != -1 {
				// In preorder, once we hit a node whose parent chain leaves n, break.
				// Find whether j is still in subtree of n by walking parent chain:
				inSub := false
				pp := parents[j]
				for pp >= 0 {
					if pp == n {
						inSub = true
						break
					}
					pp = parents[pp]
				}
				if !inSub {
					break
				}
			}
		}
		cur := left + selfW[n]
		for _, ch := range kids {
			layoutFn(ch, cur, cntAll[ch], depth+1)
			cur += cntAll[ch]
		}
	}
	layoutFn(0, 0, grand, 0)

	// Layout top-to-bottom:
	//   title/subtitle/search/status -> selected line -> path line -> flamegraph -> [pinned timeline + CPU panel]
	selLines := buildInfoLines("selected: "+firstFrameLabel(tm.tree)+"   value: "+strconv.FormatInt(tm.tree[0].Value, 10)+"  self: "+strconv.FormatInt(tm.tree[0].Self, 10)+"  focus: 100.00%  children: "+strconv.Itoa(len(tm.tree[0].Children)), "path: "+firstFrameLabel(tm.tree), svgInnerW)
	yTop := 92.0 + float64(len(selLines))*15.0
	histH := 36.0
	tbH := 44.0
	tlLocalY := 4.0 // histogram bars / selection rects y inside #pc-timebar group
	tlGroupH := 62.0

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
			x, tlLocalY+histH-h, math.Max(barW, 1.0), h))
	}

	for i, n := range tm.tree {
		x := float64(svgMarginX) + xpos[i]/grand*float64(svgInnerW)
		w := widths[i] / grand * float64(svgInnerW)
		if w < 0.01 {
			w = 0.01
		}
		if x+w > float64(svgWidth-svgMarginX) {
			w = float64(svgWidth-svgMarginX) - x
		}
		if w < 0.01 {
			w = 0.01
		}
		y := yTop + float64(depths[i])*svgFrameH
		color := barHexColor(scheme, n.Label)
		rects.WriteString(fmt.Sprintf("<g class=\"fnode\" data-i=\"%d\"><title>%s</title><rect x=\"%.2f\" y=\"%.2f\" width=\"%.2f\" height=\"%d\" fill=\"%s\" stroke=\"white\" stroke-width=\"0.4\"/><text x=\"%.2f\" y=\"%.2f\" font-size=\"12\" fill=\"#222\" pointer-events=\"none\">%s</text></g>\n",
			i, escapeXML(n.Label), x, y, w, svgFrameH-1, color, x+3, y+13, escapeXML(shorten(n.Label, int(w/7.2)))))
	}

	graphBottom := yTop + float64(maxDepth+1)*svgFrameH
	cpuCellsSVG, cpuPanelH := buildCPUColumnsSVG(cpuList, noTime)
	// Static (non-JS) fallback stacks timeline + CPU panel near the bottom of the initial canvas.
	// In browsers, JS pinCpuPanel() pins both to the bottom of the viewport independently of flamegraph size.
	// Reserve extra bottom space equal to the dock height so scrolling to the very bottom always
	// brings the lowest flamegraph row fully above the pinned dock.
	dockH := tlGroupH + 6.0 + cpuPanelH
	svgHeight := int(math.Ceil(math.Max(graphBottom+2*dockH+24.0, 900.0)))
	cpuPanelY := float64(svgHeight) - cpuPanelH - 8.0
	tlTop := cpuPanelY - 6.0 - tlGroupH
	t0ms := tlStart(tl) / 1000000
	_, tzSec := time.Now().Local().Zone()
	tzName := time.Now().Local().Format("MST")
	metaJSON := fmt.Sprintf(`{"nf":%d,"nb":%d,"t0ms":%d,"span":%d,"noTime":%t,"ncpu":%d,"innerW":%d,"marginX":%d,"histY":%.1f,"histH":%d,"minW":0.6,"tzSec":%d}`,
		len(tm.tree), tlNB, t0ms, tlSpan(tl), noTime, len(cpuList), int(svgInnerW), svgMarginX, tlLocalY, int(histH), tzSec)
	subTitleTz := fmt.Sprintf("Timeline & CPUs fixed at bottom of window | Drag timeline to select (dbl-click resets) | Click frame to zoom | %s", tzName)

	metaJSON = strings.Replace(metaJSON, `"minW":0.6`, fmt.Sprintf(`"minW":0.6,"svgW":%d,"svgH":%d,"panelH":%.1f,"yTop":%.1f,"frameH":%.1f,"tlGroupH":%.1f,"cpuNaturalY":%.1f`, svgWidth, svgHeight, cpuPanelH, yTop, float64(svgFrameH), tlGroupH, cpuPanelY), 1)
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
		"__HIST_Y__":        strconv.FormatInt(int64(tlLocalY), 10),
		"__TL_BG_H__":       strconv.FormatInt(int64(tlGroupH), 10),
		"__HIST_H__":        strconv.FormatInt(int64(histH), 10),
		"__TB_H__":          strconv.FormatInt(int64(tbH), 10),
		"__TL_Y__":          fmt.Sprintf("%.1f", tlTop),
		"__TICK_Y__":        fmt.Sprintf("%.1f", tlLocalY+tbH+9.0),
		"__INFO_SVG__":      buildInfoSVG(selLines, yTop),
		"__CPU_PANEL_Y__":   fmt.Sprintf("%.1f", cpuPanelY),
		"__T0_LABEL__":      escapeXML(t0Label),
		"__T1_LABEL__":      escapeXML(t1Label),
		"__SUBTITLE__":      escapeXML(subTitleTz),
		"__INIT_STATUS__":   escapeXML(initStatus),
		"__TITLE__":         escapeXML("profile-capture flamegraph - " + filepathBase(srcPath)),
		"__HIST_SVG__":      histSVG.String(),
		"__CPU_CELLS_SVG__": cpuCellsSVG,
		"__PANEL_H__":       strconv.FormatInt(int64(cpuPanelH), 10),
		"__NCPU_LABEL__":    strconv.Itoa(len(cpuList)),
		"__BTN_FOLD_X__":    strconv.Itoa(svgWidth - svgMarginX - 200),
		"__BTN_FOLD_TX__":   strconv.Itoa(svgWidth - svgMarginX - 200 + 22),
		"__BTN_ALL_X__":     strconv.Itoa(svgWidth - svgMarginX - 152),
		"__BTN_ALL_TX__":    strconv.Itoa(svgWidth - svgMarginX - 152 + 20),
		"__BTN_NONE_X__":    strconv.Itoa(svgWidth - svgMarginX - 106),
		"__BTN_NONE_TX__":   strconv.Itoa(svgWidth - svgMarginX - 106 + 21),
		"__BTN_INV_X__":     strconv.Itoa(svgWidth - svgMarginX - 58),
		"__BTN_INV_TX__":    strconv.Itoa(svgWidth - svgMarginX - 58 + 24),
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

func firstFrameLabel(tree []*Node) string {
	if len(tree) == 0 || tree[0] == nil {
		return ""
	}
	return tree[0].Label
}

func buildInfoLines(selText, pathText string, innerW int64) []string {
	maxChars := int(innerW-8) / 7
	if maxChars < 40 {
		maxChars = 40
	}
	var out []string
	for _, s := range []string{selText, pathText} {
		r := []rune(s)
		for len(r) > maxChars {
			out = append(out, string(r[:maxChars]))
			r = r[maxChars:]
		}
		out = append(out, string(r))
	}
	return out
}

func buildInfoSVG(lines []string, yTop float64) string {
	var b strings.Builder
	firstY := yTop - 14.0
	b.WriteString(`<g id="pc-selected-group" font-family="Verdana, Arial, sans-serif" font-size="12" fill="#1a252f" font-weight="bold"><title id="pc-selected-title">` + escapeXML(firstFrameLabelText(lines)) + `</title>`)
	if len(lines) > 0 {
		fmt.Fprintf(&b, `<text x="%d" y="%.1f" font-size="12">%s</text>`, svgMarginX, firstY, escapeXML(lines[0]))
	}
	b.WriteString(`</g>`)
	b.WriteString(`<g id="pc-path-group" font-family="Verdana, Arial, sans-serif" font-size="11" fill="#444444"><title id="pc-path-title">path: ` + escapeXML(firstFrameLabelPath(lines)) + `</title>`)
	for i := 1; i < len(lines); i++ {
		fmt.Fprintf(&b, `<text x="%d" y="%.1f" font-size="11">%s</text>`, svgMarginX, firstY+float64(i)*15, escapeXML(lines[i]))
	}
	b.WriteString(`</g>`)
	return b.String()
}

func firstFrameLabelText(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func firstFrameLabelPath(lines []string) string {
	if len(lines) <= 1 {
		return ""
	}
	return strings.TrimPrefix(lines[1], "path: ")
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

func buildCPUColumnsSVG(cpus []int, noTime bool) (string, float64) {
	if len(cpus) == 0 || (len(cpus) == 1 && cpus[0] == 0 && noTime) {
		return "", 36.0
	}
	const (
		gapX         = 3.0
		rowPitch     = 17.0
		maxCellW     = 34.0
		minCellW     = 14.0
		comfortCellW = 20.0
		maxTriedRows = 8
	)
	n := len(cpus)
	// Maximum columns per row so cells never overflow svgInnerW horizontally.
	maxCols := int(math.Floor((float64(svgInnerW) + gapX) / (minCellW + gapX)))
	if maxCols < 1 {
		maxCols = 1
	}

	perRow := n
	for r := 1; r <= maxTriedRows; r++ {
		pr := (n + r - 1) / r
		if pr > maxCols {
			pr = maxCols
		}
		w := (float64(svgInnerW) - float64(pr-1)*gapX) / float64(pr)
		if r == 1 || w >= comfortCellW || r == maxTriedRows {
			perRow = pr
			break
		}
	}
	if perRow < 1 {
		perRow = 1
	}
	rows := (n + perRow - 1) / perRow
	cellW := (float64(svgInnerW) - float64(perRow-1)*gapX) / float64(perRow)
	if cellW > maxCellW {
		cellW = maxCellW
	}
	pitch := cellW + gapX
	fontSize := math.Min(9.0, math.Max(6.0, (cellW-1.5)/1.95))
	textBaseY := (15.0 + fontSize*0.72) / 2.0

	var sb strings.Builder
	for i, cpu := range cpus {
		r := i / perRow
		c := i % perRow
		x := float64(svgMarginX) + float64(c)*pitch
		y := 22.0 + float64(r)*rowPitch
		fmt.Fprintf(&sb, `<g class="pc-cpu-cell" data-cpu="%d" style="cursor:pointer"><title>CPU %d (click to toggle, double-click to isolate)</title><rect x="%.2f" y="%.1f" width="%.2f" height="15" rx="2" fill="#5dade2" stroke="#d35400" stroke-width="0.6"/>`, cpu, cpu, x, y, cellW)
		if cellW >= 11 {
			fmt.Fprintf(&sb, `<text x="%.2f" y="%.1f" font-size="%.1f" text-anchor="middle" fill="#fff" pointer-events="none">%d</text>`, x+cellW/2, y+textBaseY, fontSize, cpu)
		}
		sb.WriteString(`</g>` + "\n")
	}
	panelH := 22.0 + float64(rows)*rowPitch + 4.0
	return sb.String(), panelH
}
