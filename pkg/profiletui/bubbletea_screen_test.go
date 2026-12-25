package tui

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// simulateStandardRenderer reproduces Bubble Tea's standardRenderer.flush() screen behavior:
// splitting View() on '\n', dropping lines from the top when len > height, moving cursor up,
// writing \r\n between lines, and clearing leftover lines.
type screenSim struct {
	width  int
	height int
	lines  []string
	topRow int
}

func newScreenSim(w, h int) *screenSim {
	return &screenSim{width: w, height: h, lines: make([]string, h)}
}

var ansiSeqRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func (s *screenSim) render(view string, altScreen bool, prevLines int) int {
	newLines := strings.Split(view, "\n")
	if s.height > 0 && len(newLines) > s.height {
		newLines = newLines[len(newLines)-s.height:]
	}
	// altScreen starts at home (row 0). Non-altScreen moves up prevLines-1.
	startRow := 0
	if !altScreen {
		s.topRow = prevLines - 1
		if s.topRow < 0 {
			s.topRow = 0
		}
		startRow = s.topRow
	}
	out := make([]string, max(len(s.lines), startRow+len(newLines)))
	copy(out, s.lines)
	for i := 0; i < len(newLines); i++ {
		line := ansi.Truncate(newLines[i], s.width, "")
		out[startRow+i] = ansi.Strip(line)
	}
	if prevLines > len(newLines) && altScreen {
		for i := startRow + len(newLines); i < startRow+prevLines && i < len(out); i++ {
			out[i] = ""
		}
	}
	s.lines = out
	if altScreen {
		return len(newLines)
	}
	return len(newLines)
}

func TestSimulatedBubbleTeaScreenShowsSelectedAndWraps(t *testing.T) {
	// Build a model with a selected name long enough to require truncation at width=80,
	// and run screen simulation at width=180 so value/self/focus/children stay visible.
	m := &Model{summary: "sim", width: 180, height: 24, lang: langZH}
	r1 := strings.Repeat("VeryLongFunctionTemplateParam<SomeNamespace::InnerType, 0x12345>", 3)
	r2 := strings.Repeat("AnotherDeepFrameWithTemplates<std::vector<int, std::allocator<int>>>", 3)
	r3 := "LeafFnX"
	rootN := &Node{Label: "root_proc", Level: 1, Value: 22}
	a := &Node{Label: r1, Level: 2, Value: 22, Self: 1, Parent: rootN}
	b := &Node{Label: r2, Level: 3, Value: 21, Self: 2, Parent: a}
	c := &Node{Label: r3, Level: 4, Value: 19, Self: 19, Parent: b}
	rootN.Children = []*Node{a}
	a.Children = []*Node{b}
	b.Children = []*Node{c}
	m.tree = treeNodes{rootN, a, b, c}
	m.visible = m.tree
	m.cursor = 3 // select leaf c

	prev := 0
	sim := newScreenSim(m.width, m.height)
	// Render multiple frames as happens on key presses.
	for frame := 0; frame < 4; frame++ {
		v := m.View()
		require.False(t, strings.HasSuffix(v, "\n"), "View() must NOT have trailing newline (frame %d)", frame)
		split := strings.Split(v, "\n")
		require.Equal(t, m.height, len(split), "View() must produce exactly m.height lines (frame %d)", frame)
		for _, ln := range split {
			require.LessOrEqual(t, ansi.StringWidth(ln), m.width)
		}
		prev = sim.render(v, true, prev)
		_ = prev

		nonEmpty := []string{}
		for _, l := range sim.lines {
			if strings.TrimSpace(l) != "" {
				nonEmpty = append(nonEmpty, strings.TrimSpace(l))
			}
		}
		require.NotEmpty(t, nonEmpty)
		selNode := m.selectedNode()
		// First visible line on the simulated screen MUST start with "selected: <current node>"!
		require.True(t, strings.HasPrefix(nonEmpty[0], "文件: "), "sim screen first line = %q, want 文件: ", nonEmpty[0])
		require.True(t, strings.HasPrefix(nonEmpty[1], "当前选中: "), "sim screen line 2 = %q, want 当前选中: ", nonEmpty[1])

		// Selected line block must contain value/self/focus/children right after selected.
		joinedHead := strings.Join(nonEmpty[:min(len(nonEmpty), 6)], "")
		require.Contains(t, joinedHead, "value: "+strconv.FormatInt(selNode.Value, 10))
		require.Contains(t, joinedHead, "self: "+strconv.FormatInt(selNode.Self, 10))
		require.Contains(t, joinedHead, "focus:")
		require.Contains(t, joinedHead, "children:")

		// Header lines: 0=文件, 1=当前选中, 2=调用路径, 3=separator.
		simLines := strings.Split(m.View(), "\n")
		require.Contains(t, simLines[2], "调用路径: root_proc")
		if ansi.StringWidth(simLines[2]) >= 180 {
			require.True(t, strings.HasSuffix(simLines[2], "..."))
		}
		require.True(t, strings.HasPrefix(simLines[3], "---"), "line 4 must be separator: %q", simLines[3])

		// Bottom lines on the simulated screen must have keys hint and status.
		require.Contains(t, nonEmpty[len(nonEmpty)-1], "系统:")
		require.Contains(t, nonEmpty[len(nonEmpty)-2], "时间轴:")
		require.Contains(t, nonEmpty[len(nonEmpty)-3], "状态:")

		// Simulate moving selection via keys so Bubble Tea renders a changed buffer.
		m.moveVertical(-1)
	}

	// Also simulate non-altScreen rendering to ensure first line survives height clamping.
	sim2 := newScreenSim(180, 30)
	m.width, m.height = 180, 30
	prevLines := 0
	for frame := 0; frame < 3; frame++ {
		prevLines = sim2.render(m.View(), false, prevLines)
		topNonEmpty := ""
		for _, l := range sim2.lines {
			if strings.TrimSpace(l) != "" {
				topNonEmpty = strings.TrimSpace(l)
				break
			}
		}
		require.True(t, strings.HasPrefix(topNonEmpty, "文件:"), "non-altScreen frame %d top=%q", frame, topNonEmpty)
	}
	_ = tea.KeyRunes
	_ = strconv.Itoa
}
