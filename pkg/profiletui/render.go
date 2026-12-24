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

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	headerLines = 4
	footerLines = 6
	tlBarLines  = 4
)

func (m *Model) viewportHeight() int {
	extra := 0
	if m.TLActive() {
		extra = tlBarLines
	}
	return max(m.height-headerLines-footerLines-extra, 0)
}

func (m *Model) safeWidth() int {
	return max(m.width, 1)
}

func (m Model) View() string { //nolint:gocritic // Update returns Model values to Bubble Tea.
	if m.view == viewTopTable {
		tv := m.renderTopTable()
		if m.TLActive() {
			lines := strings.SplitN(tv, "\n", 4)
			if len(lines) == 4 {
				tv = lines[0] + "\n" + lines[1] + "\n" + m.renderTimelineBars() + lines[2] + "\n" + lines[3]
			}
		}
		return m.clipToViewport(tv)
	}
	focus := m.visible.root()
	if focus == nil {
		return ""
	}

	var content, view string
	verticalKeys := "↑ parent  ↓ child/root"
	if m.view == viewFrames {
		content = m.renderList(focus.Value)
		verticalKeys = "↑/↓ select"
		view = "all frames (v: graph)"
		if m.topTable != nil {
			view = "all frames (v: Top Table)"
		}
	} else {
		var shown int
		content, shown = m.renderFlamegraph()
		view = fmt.Sprintf("graph, %d shown (v: ALL frames, including tiny)", shown)
	}

	var out strings.Builder
	selected := m.selectedNode()
	fmt.Fprintf(&out, "profile-capture flamegraph%s  frames=%d  focus=%s\n", m.summary, len(m.visible), terminalText(focus.Label))
	fmt.Fprintf(&out, "keys: v view  %s  ←/→ sibling  enter zoom  backspace back  r root  / search  n next  q quit\n", verticalKeys)
	fmt.Fprintf(&out, "view: %s | ", view)
	if m.searching {
		fmt.Fprintf(&out, "search: %s_\n", terminalText(m.query))
	} else if m.lastSearch != "" {
		fmt.Fprintf(&out, "search: %s  matches=%d\n", terminalText(m.lastSearch), len(m.matches))
	} else {
		out.WriteString("search: none\n")
	}
	out.WriteString(strings.Repeat("-", m.safeWidth()) + "\n")
	if m.TLActive() {
		out.WriteString(m.renderTimelineBars())
	}

	out.WriteString(content)

	out.WriteString(strings.Repeat("-", m.safeWidth()) + "\n")
	out.WriteString(renderDetails(selected, focus.Value))
	return m.clipToViewport(out.String())
}

func (m *Model) clipToViewport(rendered string) string {
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	lines = lines[:min(len(lines), max(m.height, 1))]
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.safeWidth(), "")
	}

	return strings.Join(lines, "\n") + "\n"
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
	hexCol := barHexColor(m.colorScheme, node.Label)
	bg := nearestANSI256(hexCol)
	fg := lipgloss.Color("0")
	// Grafana behavior: when searching, non-matching bars are muted grey; ancestors above focus are muted.
	if m.lastSearch != "" && len(m.matches) > 0 {
		focus := m.visible.root()
		if !m.nodeOrDescendantInMatches(node, focus) {
			bg = lipgloss.Color("250") // muted neutral grey like Grafana background.secondary
			fg = lipgloss.Color("235")
		}
	}
	if selected {
		label = ">" + label
		bg = lipgloss.Color("31")
		fg = lipgloss.Color("15")
	}
	style := lipgloss.NewStyle().Background(bg).Foreground(fg)
	tail := ""
	if width > 3 {
		tail = "..."
	}
	label = ansi.Truncate(label, width, tail)
	label += strings.Repeat(" ", width-ansi.StringWidth(label))

	return style.Render(label)
}

func renderDetails(node *Node, focusValue int64) string {
	shortcuts := "keys: v view  ↑/↓ parent/child  ←/→ sibling  enter zoom  backspace back  r root  / search  n next  s sort  q quit\n"
	if node == nil {
		return "selected: none\n" + shortcuts
	}
	return fmt.Sprintf("selected: %s\nvalue: %d  self: %d  focus: %.2f%%  children: %d\npath: %s\n%s",
		terminalText(node.Label), node.Value, node.Self, percent(node.Value, focusValue), len(node.Children), terminalText(nodePath(node)), shortcuts)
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

// nearestANSI256 maps a hex color to the closest xterm 256-color cube / grayscale entry.
func nearestANSI256(hex string) lipgloss.Color {
	if len(hex) != 7 || hex[0] != '#' {
		return lipgloss.Color("220")
	}
	r := hexByte(hex[1:3])
	g := hexByte(hex[3:5])
	b := hexByte(hex[5:7])
	bestIdx := 16
	bestDist := 1 << 30
	cubeVals := [6]int{0, 95, 135, 175, 215, 255}
	// 6x6x6 color cube
	for ri := 0; ri < 6; ri++ {
		for gi := 0; gi < 6; gi++ {
			for bi := 0; bi < 6; bi++ {
				dr := r - cubeVals[ri]
				dg := g - cubeVals[gi]
				db := b - cubeVals[bi]
				d := dr*dr*30/100 + dg*dg*59/100 + db*db*11/100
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
		dr, dg, db := r-v, g-v, b-v
		d := (dr*dr + dg*dg + db*db) * 33 / 100
		if d < bestDist {
			bestDist = d
			bestIdx = 232 + i
		}
	}
	return lipgloss.Color(fmt.Sprint(bestIdx))
}

func hexByte(s string) int {
	v, _ := strconv.ParseUint(s, 16, 8)
	return int(v)
}
