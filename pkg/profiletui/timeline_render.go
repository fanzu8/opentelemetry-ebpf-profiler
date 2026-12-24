package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var tlBarChars = []rune{' ', '▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// renderTimelineBars renders a 3-line time histogram + continuous selection marker + hint row.
func (m *Model) renderTimelineBars() string {
	width := max(m.safeWidth()-2, 10)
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

	// Color histogram runs: outside selection in dim grey, inside selection in bright blue.
	selStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
	outStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("240"))

	var histOut strings.Builder
	for x := 0; x < width; {
		inSel := (x*nb/width) >= m.tlLo && (x*nb/width) <= m.tlHi
		j := x + 1
		for j < width {
			bc := j * nb / width
			nextIn := bc >= m.tlLo && bc <= m.tlHi
			if nextIn != inSel {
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
		if inSel {
			histOut.WriteString(selStyle.Render(string(seg)))
		} else {
			histOut.WriteString(outStyle.Render(string(seg)))
		}
		x = j
	}

	// Continuous selection line using plain ASCII so no glyph width or background seams appear.
	mark := make([]byte, width)
	for i := range mark {
		mark[i] = '-'
	}
	lPos := m.tlLo * width / nb
	rPos := (m.tlHi+1)*width/nb - 1
	if lPos >= width {
		lPos = width - 1
	}
	if rPos >= width {
		rPos = width - 1
	}
	if lPos > rPos {
		lPos = rPos
	}
	mark[lPos] = '['
	mark[rPos] = ']'
	for i := lPos + 1; i < rPos; i++ {
		mark[i] = '='
	}
	selLine := selStyle.Render(" " + string(mark))

	selMode := "right edge"
	if m.tlAnchorLeft {
		selMode = "left edge"
	}
	// Time tick labels at left / middle / right so sparse stretches are easy to read.
	tStart := time.Unix(0, m.tl.T0).Format("15:04:05.000")
	tMid := time.Unix(0, m.tl.T0+m.tl.span()/2).Format("15:04:05.000")
	tEnd := time.Unix(0, m.tl.T1).Format("15:04:05.000")
	ticks := leftCenterRight(tStart, tMid, tEnd, width)
	gearName := "2:std"
	switch m.tlGear {
	case 1:
		gearName = "1:coarse"
	case 3:
		gearName = "3:fine"
	}
	hint := fmt.Sprintf(" timeline: 1/2/3 step=%s  tab edge(%s)  ,/. move  </> shift  +/- size  c cpu  0 reset", gearName, selMode)
	return " " + histOut.String() + "\n" + selLine + "\n " + ticks + "\n" + ansi.Truncate(hint, m.safeWidth(), "") + "\n"
}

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
