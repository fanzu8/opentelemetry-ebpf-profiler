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

package tui

import (
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	tlBarLines = 4 // separator line + histogram + bracket line + tick labels
	footerMeta = 3 // status line + timeline keys line + system keys line
)

func (m *Model) headerLines() int {
	return 4 // file (1 line), selected + value (1 line), path (1 line), separator (1 line)
}

func (m *Model) viewportHeight() int {
	return max(m.height-m.headerLines()-footerMeta-len(m.renderFooterGraphic()), 0)
}

// renderFooterGraphic returns the timeline graphic lines (4 lines when TL active, else 0).
func (m *Model) renderFooterGraphic() []string {
	if !m.TLActive() {
		return nil
	}
	return strings.Split(strings.TrimSuffix(m.renderTimelineBars(), "\n"), "\n")
}

func (m *Model) safeWidth() int {
	return max(m.width, 1)
}

// renderHeader builds the fixed 4-line top info block (truncated with ... on overflow):
//
//	line 1: 文件: <filename>          (or File: <filename> in English)
//	line 2: 当前选中: <name> value... (or selected: <name> value... in English)
//	line 3: 调用路径: <root > leaf>   (or path: <root > leaf> in English)
//	line 4: separator
//
// Press 'p' to copy the full untruncated path to the clipboard.
func (m *Model) renderHeader() []string {
	w := m.safeWidth()
	selText, valText, pathText := m.topInfoTexts()
	selPrefix := m.txt("当前选中: ", "selected: ")
	pathPrefix := m.txt("调用路径: ", "path: ")
	selBody := strings.TrimPrefix(selText, "selected: ")
	pathBody := strings.TrimPrefix(pathText, "path: ")

	// Keep value/self/focus/children stats fully visible on the right.
	stats := "  " + valText
	statsW := ansi.StringWidth(stats)
	maxSelW := w - statsW
	if maxSelW < 0 {
		maxSelW = 0
	}
	prefixW := ansi.StringWidth(selPrefix)
	bodyBudget := maxSelW - prefixW
	var line2 string
	switch {
	case maxSelW == 0 || prefixW >= maxSelW:
		line2 = ansi.Truncate(selPrefix+selBody+stats, w, "...")
	case ansi.StringWidth(selBody) <= bodyBudget:
		line2 = selPrefix + selBody + stats
	case bodyBudget < 5:
		line2 = ansi.Truncate(selPrefix, maxSelW, "") + stats
	default:
		keepStart := max(2, bodyBudget*45/100)
		keepEnd := max(1, bodyBudget-keepStart-3)
		leftPart := ansi.Truncate(selBody, keepStart, "")
		rightPart := ansi.TruncateLeft(selBody, ansi.StringWidth(selBody)-keepEnd, "")
		line2 = ansi.Truncate(selPrefix+leftPart+"..."+rightPart+stats, maxSelW+len(stats), "") + stats
	}

	filePrefix := m.txt("文件: ", "File: ")
	fname := m.fileName
	if fname == "" {
		fname = m.txt("(未命名)", "(unnamed)")
	}
	out := []string{
		ansi.Truncate(filePrefix+fname, w, "..."),
		line2,
		ansi.Truncate(pathPrefix+pathBody, w, "..."),
	}
	if m.searching || m.lastSearch != "" {
		out = append(out, ansi.Truncate(m.searchStatusLine(), w, "..."))
	}
	out = append(out, strings.Repeat("-", w))
	return out
}

// searchStatusLine shows the live search query, match count, current match position,
// and how to navigate matches or clear the search. Kept on its own header line so it
// is never pushed off-screen by narrow terminal widths.
func (m *Model) searchStatusLine() string {
	cursorPos := 0
	totalMatches := 0
	for i, n := range m.visible {
		if m.matches[n] {
			totalMatches++
			if i == m.cursor {
				cursorPos = totalMatches
			}
		}
	}
	if m.searching {
		if m.isEN() {
			if strings.TrimSpace(m.query) == "" {
				return "Search(/): " + m.query + "_  (type to filter; enter=apply, esc=cancel)"
			}
			return fmt.Sprintf("Search(/): %s_  matches=%d (cur=%d); enter=apply, esc=cancel", m.query, totalMatches, cursorPos)
		}
		return fmt.Sprintf("搜索(/): %s_  匹配=%d (当前=%d); 回车=确认, esc=取消", m.query, totalMatches, cursorPos)
	}
	if m.isEN() {
		return fmt.Sprintf("Search: %s; matches=%d (cur=%d); n/N=next/prev, esc=clear", m.lastSearch, totalMatches, cursorPos)
	}
	return fmt.Sprintf("搜索: %s; 匹配=%d (当前=%d); n/N=下一个/上一个, esc=清除", m.lastSearch, totalMatches, cursorPos)
}

func (m *Model) topInfoTexts() (selStr, valStr, pathStr string) {
	focus := m.visible.root()
	focusVal := int64(0)
	if focus != nil {
		focusVal = focus.Value
	}
	if m.view == viewTopTable && m.topTable != nil {
		top := m.topTable
		if len(top.rows) > 0 && top.cursor >= 0 && top.cursor < len(top.rows) {
			r := top.rows[top.cursor]
			sortMode := "Self"
			if top.sortByTotal {
				sortMode = "Total"
			}
			return "selected: " + terminalText(r.name),
				fmt.Sprintf("value: %d  self: %d  focus: %.2f%%  total: %d", r.weights.self, r.weights.self, percent(r.weights.total, totalTopValue(top.rows)), r.weights.total),
				"path: Top functions sorted by " + sortMode
		}
		return "selected: none", "value: 0  self: 0  focus: 0.00%  children: 0", "path: -"
	}

	node := m.selectedNode()
	if node == nil {
		return "selected: none", "value: 0  self: 0  focus: 0.00%  children: 0", "path: -"
	}
	selStr = "selected: " + terminalText(node.Label)
	valStr = fmt.Sprintf("value: %d  self: %d  focus: %.2f%%  children: %d", node.Value, node.Self, percent(node.Value, focusVal), len(node.Children))
	pathStr = "path: " + terminalText(nodePath(node))
	return selStr, valStr, pathStr
}

func totalTopValue(rows []topRow) int64 {
	var s int64
	for _, r := range rows {
		s += r.weights.total
	}
	return s
}

func (m Model) View() string { //nolint:gocritic // Update returns Model values to Bubble Tea.
	focus := m.visible.root()
	if focus == nil {
		return ""
	}
	header := m.renderHeader()
	content := m.renderBodyLines(focus)

	footer := append(m.renderFooterGraphic(), m.statusLine(), m.timelineControlLine(), m.keysHint())

	// Fit header + content + footer within m.height while NEVER dropping the top
	// 'selected:' line and NEVER dropping the bottom cpu/step/keys lines.
	budget := max(m.height, 1)
	if len(header)+len(footer)+1 > budget {
		// Extremely small terminal or very long header: trim middle of header's path section,
		// keeping first selected line(s) and footer intact.
		maxHeader := max(1, budget-len(footer)-1)
		if len(header) > maxHeader {
			header = header[:maxHeader]
			header[maxHeader-1] = strings.Repeat("-", m.safeWidth())
		}
	}
	remContent := budget - len(header) - len(footer)
	if remContent < 0 {
		remContent = 0
	}
	if len(content) > remContent {
		content = content[:remContent]
	} else if len(content) < remContent {
		for len(content) < remContent {
			content = append(content, "")
		}
	}

	lines := make([]string, 0, budget)
	lines = append(lines, header...)
	lines = append(lines, content...)
	lines = append(lines, footer...)
	if len(lines) > budget {
		lines = lines[:budget]
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.safeWidth(), "")
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderBodyLines(focus *Node) []string {
	switch m.view {
	case viewTopTable:
		return strings.Split(strings.TrimSuffix(m.renderTopTable(), "\n"), "\n")
	case viewFrames:
		return strings.Split(strings.TrimSuffix(m.renderList(focus.Value), "\n"), "\n")
	default:
		content, _ := m.renderFlamegraph()
		return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	}
}

func (m *Model) statusLine() string {
	return m.statusLineText()
}

// keysHint renders the system shortcuts line:
// 系统: 视图(v); 选框(↑↓←→); 聚焦(enter); 返回(bksp); 根(r); 搜索(/); 切CPU(c); 复位(0); 复制path(p); 语言(l); 退出(q);
func (m *Model) keysHint() string {
	var toks []string
	if m.isEN() {
		toks = []string{
			"View(v)", "Select(↑↓←→)", "Focus(enter)", "Back(bksp)", "Root(r)",
			"Search(/)", "Match(n/N)", "CPU(c)", "Reset(0)", "CopyPath(p)", "中文(l)", "Quit(q)",
		}
	} else {
		toks = []string{
			"视图(v)", "选框(↑↓←→)", "聚焦(enter)", "返回(bksp)", "根(r)",
			"搜索(/)", "匹配(n/N)", "切CPU(c)", "复位(0)", "复制path(p)", "en(l)", "退出(q)",
		}
	}
	prefix := m.txt("系统: ", "System: ")
	return ansi.Truncate(prefix+strings.Join(toks, "; ")+";", m.safeWidth(), ";")
}

// renderFlamegraph packs siblings horizontally and places children one row below.
func (m *Model) renderFlamegraph() (string, int) {
	rows := make([]strings.Builder, m.viewportHeight())
	columns := make([]int, len(rows))
	shown := 0
	width := m.safeWidth()
	focus := m.visible.root()
	selected := m.selectedNode()
	var selectedPath []*Node
	for node := selected; node != nil; node = node.Parent {
		selectedPath = append(selectedPath, node)
		if node == focus {
			break
		}
	}
	slices.Reverse(selectedPath)
	cursorRow := len(selectedPath) - 1 - m.offset
	cursorColumn := -1

	var draw func(node *Node, left, right, depth int)
	draw = func(node *Node, left, right, depth int) {
		if depth >= m.offset+len(rows) || node.Value <= 0 {
			return
		}
		if left >= right {
			// Every descendant of a zero-width frame shares its column boundary.
			if depth < len(selectedPath) && selectedPath[depth] == node {
				cursorColumn = min(left, width-1)
			}
			return
		}
		if depth >= m.offset {
			row := depth - m.offset
			rows[row].WriteString(strings.Repeat(" ", left-columns[row]))
			rows[row].WriteString(m.renderBlock(node, right-left, node == selected))
			columns[row] = right
			shown++
		}

		// Cumulative boundaries keep adjacent blocks aligned and preserve self time.
		consumed := min(max(node.Self, 0), node.Value)
		start := left + frameColumn(consumed, node.Value, right-left)
		for _, child := range node.Children {
			consumed += min(max(child.Value, 0), node.Value-consumed)
			end := left + frameColumn(consumed, node.Value, right-left)
			draw(child, start, end, depth+1)
			start = end
		}
	}
	if focus != nil {
		draw(focus, 0, width, 0)
	}

	var out strings.Builder
	for i := range rows {
		line := rows[i].String()
		if i == cursorRow && cursorColumn >= 0 {
			line = overlayCursor(line, cursorColumn, m.renderBlock(selected, 1, true))
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}

	return out.String(), shown
}

// overlayCursor replaces a terminal cell without shifting the following text.
func overlayCursor(line string, column int, cursor string) string {
	start := 0
	for rest := line; rest != ""; {
		_, width, size, _ := ansi.DecodeSequence(rest, ansi.NormalState, nil)
		end := start + width
		if column < end {
			// Clear every cell occupied by the overwritten grapheme.
			before := ansi.Truncate(line, start, "") + strings.Repeat(" ", column-start)
			after := strings.Repeat(" ", end-column-1) + ansi.TruncateLeft(line, end, "")
			return before + cursor + after
		}
		start = end
		rest = rest[size:]
	}
	return line + strings.Repeat(" ", column-start) + cursor
}

// renderList exposes every frame independently of its proportional graph width.
func (m *Model) renderList(focusValue int64) string {
	viewport := m.viewportHeight()
	start := max(0, m.cursor-viewport+1)
	end := min(len(m.visible), start+viewport)
	var out strings.Builder
	for index := start; index < end; index++ {
		node := m.visible[index]
		marker := "  "
		if m.matches[node] {
			marker = "* "
		}
		if index == m.cursor {
			marker = "> "
		}
		suffix := fmt.Sprintf(" %.2f%%", percent(node.Value, focusValue))
		labelWidth := max(0, m.safeWidth()-len(marker)-len(suffix))
		out.WriteString(marker + padLabel(node.Label, labelWidth) + suffix + "\n")
	}
	out.WriteString(strings.Repeat("\n", viewport-(end-start)))

	return out.String()
}

func padLabel(name string, width int) string {
	label := ansi.Truncate(terminalText(name), width, "")
	return label + strings.Repeat(" ", width-ansi.StringWidth(label))
}

func (m *Model) renderBlock(node *Node, width int, selected bool) string {
	label := terminalText(node.Label)
	bgCode := ansi256BgCode(barHexColor(m.colorScheme, node.Label))
	fgCode := "38;5;235" // dark text on colored bars for readability
	// Muted grey for non-matching bars during search.
	if m.lastSearch != "" && len(m.matches) > 0 {
		focus := m.visible.root()
		if !m.nodeOrDescendantInMatches(node, focus) {
			bgCode = "48;5;250"
			fgCode = "38;5;235"
		}
	}
	if selected {
		label = ">" + label
		bgCode = "48;5;25" // distinct deep blue cursor highlight (does not collide with fire/grafana hues)
		fgCode = "38;5;15" // bright white text
	}
	tail := ""
	if width > 3 {
		tail = "..."
	}
	label = ansi.Truncate(label, width, tail)
	label += strings.Repeat(" ", width-ansi.StringWidth(label))

	// Emit standard xterm-256 SGR sequences directly (bypassing lipgloss TERM-based
	// color degradation so colors are preserved under TERM=xterm/screen as well).
	return "\x1b[" + bgCode + ";" + fgCode + "m" + label + "\x1b[0m"
}

// ansi256BgCode maps a hex RGB color to an xterm-256 background SGR parameter ("48;5;NNN").
func ansi256BgCode(hex string) string {
	idx := nearestANSI256(hex)
	return "48;5;" + idx
}

// frameColumn scales weights without overflowing or losing int64 precision.
func frameColumn(value, total int64, width int) int {
	if value <= 0 || total <= 0 {
		return 0
	}
	if value >= total {
		return width
	}
	hi, lo := bits.Mul64(uint64(value), uint64(width))
	column, _ := bits.Div64(hi, lo, uint64(total))
	return int(column)
}

func percent(value, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(value) * 100 / float64(total)
}

func nodePath(node *Node) string {
	var labels []string
	for current := node; current != nil; current = current.Parent {
		labels = append(labels, current.Label)
	}
	slices.Reverse(labels)
	return strings.Join(labels, " > ")
}

// terminalText makes untrusted text printable before styling or truncation.
func terminalText(value string) string {
	quoted := strconv.Quote(value)
	return strings.ReplaceAll(quoted[1:len(quoted)-1], `\"`, `"`)
}

// nodeOrDescendantInMatches reports whether node itself or any child within the
// visible list matches the current search (keeps matching subtrees colored).
func (m *Model) nodeOrDescendantInMatches(node *Node, _ *Node) bool {
	if m.matches[node] {
		return true
	}
	seenSelf := false
	nodeLevel := node.Level
	for _, n := range m.visible {
		if n == node {
			seenSelf = true
			continue
		}
		if !seenSelf {
			continue
		}
		if n.Level <= nodeLevel {
			break
		}
		if m.matches[n] {
			return true
		}
	}
	return false
}

// nearestANSI256 maps a hex color to the closest xterm 256-color cube / grayscale entry index string.
func nearestANSI256(hex string) string {
	if len(hex) != 7 || hex[0] != '#' {
		return "220"
	}
	r := hexByte(hex[1:3])
	g := hexByte(hex[3:5])
	b := hexByte(hex[5:7])
	bestIdx := 16
	bestDist := 1 << 30
	cubeVals := [6]int{0, 95, 135, 175, 215, 255}
	// 6x6x6 color cube with redmean perceptual distance
	sqDist := func(cr, cg, cb int) int {
		dr, dg, db := r-cr, g-cg, b-cb
		rmean := (r + cr) / 2
		return (512+rmean)*dr*dr/256 + 4*dg*dg + (767-rmean)*db*db/256
	}
	for ri := 0; ri < 6; ri++ {
		for gi := 0; gi < 6; gi++ {
			for bi := 0; bi < 6; bi++ {
				d := sqDist(cubeVals[ri], cubeVals[gi], cubeVals[bi])
				if d < bestDist {
					bestDist = d
					bestIdx = 16 + 36*ri + 6*gi + bi
				}
			}
		}
	}
	// grayscale ramp 232..255
	for i := 0; i < 24; i++ {
		v := 8 + i*10
		d := sqDist(v, v, v)
		if d < bestDist {
			bestDist = d
			bestIdx = 232 + i
		}
	}
	return fmt.Sprint(bestIdx)
}

func hexByte(s string) int {
	v, _ := strconv.ParseUint(s, 16, 8)
	return int(v)
}
