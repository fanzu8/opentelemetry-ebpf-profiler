package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var tlBarChars = []rune{' ', '▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// renderTimelineBars renders the 4-row timeline graphic:
// separator line, histogram, full-width bracket line, tick labels.
func (m *Model) renderTimelineBars() string {
	w := m.safeWidth()
	width := max(w-2, 10)
	nb := m.tlBuckets
	if nb <= 0 {
		nb = 1
	}
	cols := m.tlCols
	if len(cols) != nb {
		cols = m.tl.BucketTotals(nb)
	}
	peak := int64(0)
	for _, v := range cols {
		if v > peak {
			peak = v
		}
	}

	colSum := make([]int64, width)
	for x := 0; x < width; x++ {
		b0 := x * nb / width
		b1 := (x + 1) * nb / width
		if b1 <= b0 {
			b1 = b0 + 1
		}
		if b1 > nb {
			b1 = nb
		}
		for b := b0; b < b1; b++ {
			colSum[x] += cols[b]
		}
	}

	// Selected range is bright blue; unselected parts are white (255) on all lines + histogram.
	selStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
	outStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("255"))

	// Column-aligned span in [0, colsSpan]: map selection buckets [tlLo, tlHi] consistently.
	colsSpan := max(w-2, 10)
	lo, hi := m.tlLo, m.tlHi
	if lo < 0 {
		lo = 0
	}
	if hi < lo {
		hi = lo
	}
	if lo >= nb {
		lo = nb - 1
	}
	if hi >= nb {
		hi = nb - 1
	}
	if lo > hi {
		lo = hi
	}
	inRange := func(col, totalCols int) bool {
		b := col * nb / max(totalCols, 1)
		return b >= lo && b <= hi
	}

	var histOut strings.Builder
	for x := 0; x < colsSpan; {
		selFlag := inRange(x, colsSpan)
		j := x + 1
		for j < colsSpan {
			if inRange(j, colsSpan) != selFlag {
				break
			}
			j++
		}
		seg := make([]rune, 0, j-x)
		for k := x; k < j; k++ {
			idx := 0
			if peak > 0 {
				idx = int((int64(8)*colSum[k] + peak/2) / peak)
				if colSum[k] > 0 && idx < 1 {
					idx = 1
				}
				if idx > 8 {
					idx = 8
				}
			}
			seg = append(seg, tlBarChars[idx])
		}
		if selFlag {
			histOut.WriteString(selStyle.Render(string(seg)))
		} else {
			histOut.WriteString(outStyle.Render(string(seg)))
		}
		x = j
	}

	// Bracket line: same selection coloring ([ ] ==== in blue, surrounding dashes in white).
	bw := max(w, 4)
	lPos := max(0, min(lo*bw/nb, bw-1))
	rPos := max(0, min((hi+1)*bw/nb-1, bw-1))
	if rPos < lPos {
		rPos = lPos
	}
	mark := make([]byte, bw)
	for i := range mark {
		mark[i] = '-'
	}
	mark[lPos] = '['
	mark[rPos] = ']'
	for i := lPos + 1; i < rPos; i++ {
		mark[i] = '='
	}
	var selLineB strings.Builder
	selLineB.WriteString(outStyle.Render(string(mark[:lPos])))
	selLineB.WriteString(selStyle.Render(string(mark[lPos : rPos+1])))
	selLineB.WriteString(outStyle.Render(string(mark[rPos+1:])))
	selLine := selLineB.String()

	// Top separator line follows the exact same selection: blue for selected range, white outside.
	var sepB strings.Builder
	sepCols := w
	for x := 0; x < sepCols; {
		selFlag := inRange(x, sepCols)
		j := x + 1
		for j < sepCols && inRange(j, sepCols) == selFlag {
			j++
		}
		part := strings.Repeat("-", j-x)
		if selFlag {
			sepB.WriteString(selStyle.Render(part))
		} else {
			sepB.WriteString(outStyle.Render(part))
		}
		x = j
	}

	// Time tick labels at left / middle / right so sparse stretches are easy to read.
	tStart := time.Unix(0, m.tl.T0).Format("15:04:05.000")
	tMid := time.Unix(0, m.tl.T0+m.tl.span()/2).Format("15:04:05.000")
	tEnd := time.Unix(0, m.tl.T1).Format("15:04:05.000")
	ticks := leftCenterRight(tStart, tMid, tEnd, colsSpan)
	return sepB.String() + "\n " + histOut.String() + "\n" + selLine + "\n " + ticks + "\n"
}

func (m *Model) timelineControlLine() string {
	var toks []string
	if m.isEN() {
		toks = []string{
			"Step(1/2/3)", "Left([)", "Right(])", "ShiftL({)", "ShiftR(})",
			"Edge(tab)", "Zoom(+/-)",
		}
	} else {
		toks = []string{
			"步长(1/2/3)", "左([)", "右(])", "左移({)", "右移(})",
			"调左/右(tab)", "缩放(+/-)",
		}
	}
	prefix := m.txt("时间轴: ", "Time: ")
	return ansi.Truncate(prefix+strings.Join(toks, "; ")+";", m.safeWidth(), ";")
}

// statusLineText renders:
// 状态: 时间范围: <t0> ~ <t1> (<dur>s); 视图=火焰图; 步长: 粗/标/细; CPU: 全部; samples=N
// Active gear is highlighted in blue (plain text stays 粗/标/细).
func (m *Model) statusLineText() string {
	sep := m.txt("; ", "; ")
	prefix := m.txt("状态: ", "State: ") + m.txt("时间范围: ", "Range: ")
	if !m.TLActive() {
		s := m.txt("状态: 视图=", "State: View=") + m.viewDisplayName() + sep
		// Non-timeline captures have no per-window range; show summary info (file/stacks).
		return s + strings.TrimSpace(m.summary)
	}
	n0, n1 := m.tlWindowNanoseconds()
	tStart := time.Unix(0, n0).Format("15:04:05.000")
	tEnd := time.Unix(0, n1).Format("15:04:05.000")
	gearStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
	rangePart := gearStyle.Render(fmt.Sprintf("%s ~ %s (%.2fs)", tStart, tEnd, float64(n1-n0)/1e9))
	plain := m.txt("粗/标/细", "粗/标/细")
	if m.isEN() {
		plain = "Coarse/Std/Fine"
	}
	styled := plain
	switch m.tlGear {
	case 2:
		// Highlight 标 / Std
		a, b, c := splitGearLabels(plain)
		styled = a + "/" + gearStyle.Render(b) + "/" + c
	case 3:
		a, b, c := splitGearLabels(plain)
		styled = a + "/" + b + "/" + gearStyle.Render(c)
	default:
		a, b, c := splitGearLabels(plain)
		styled = gearStyle.Render(a) + "/" + b + "/" + c
	}

	cpuLabel := m.txt("全部", "all")
	if m.tlCPUFilter >= 0 {
		cpuLabel = strconv.Itoa(m.tlCPUFilter)
	}

	parts := []string{
		rangePart,
		m.txt("视图=", "View=") + m.viewDisplayName(),
		m.txt("步长: ", "Step: ") + styled,
		"CPU: " + cpuLabel,
		fmt.Sprintf("samples=%d", m.tlRangeSamples),
	}
	out := prefix + strings.Join(parts, sep) + ";"
	if m.searching {
		out += " " + m.txt("搜索: ", "Search: ") + terminalText(m.query) + "_;"
	} else if m.lastSearch != "" {
		out += " " + m.txt("搜索: ", "Search: ") + terminalText(m.lastSearch) + ";"
	}
	if m.copyNotice != "" {
		out += " " + m.copyNotice + ";"
	}
	return out
}

func splitGearLabels(s string) (string, string, string) {
	parts := strings.SplitN(s, "/", 3)
	if len(parts) != 3 {
		return s, "", ""
	}
	return parts[0], parts[1], parts[2]
}

// statusLineText renders:
// 状态: 时间范围: <t0> ~ <t1> (<dur>s); 视图=火焰图; 步长: 粗/标/细; CPU: 全部; samples=N
// Active gear is highlighted in blue (plain text stays 粗/标/细).
func leftCenterRight(l, c, r string, width int) string {
	lw := ansi.StringWidth(l)
	cw := ansi.StringWidth(c)
	rw := ansi.StringWidth(r)
	space := width - lw - rw
	if space <= cw {
		return ansi.Truncate(l+" "+r, width, "")
	}
	midStart := (width - cw) / 2
	before := midStart - lw
	if before < 1 {
		before = 1
	}
	after := space - before - cw
	if after < 1 {
		after = 1
	}
	out := l + strings.Repeat(" ", before) + c + strings.Repeat(" ", after) + r
	return ansi.Truncate(out, width, "")
}
