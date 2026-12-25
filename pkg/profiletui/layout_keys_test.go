package tui

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"
)

func TestLayoutTimelineAtBottomAndSingleKeysLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "layout.collapsed")
	require.NoError(t, os.WriteFile(p, []byte("app;main;foo;a 40\napp;main;foo;b 30\napp;main;bar 20\napp;init 10\n"), 0644))

	tl := &Timeline{
		T0:     1700000000000000000,
		T1:     1700000000000000000 + int64(10*time.Second),
		Stacks: []string{"app;main;foo;a", "app;main;bar"},
	}
	for i := 0; i < 20; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(time.Second) / 2, CPU: 0, StackID: uint32(i % 2)})
	}

	for _, withTL := range []bool{false, true} {
		m, err := BuildModelFromCollapsed(t.Context(), p)
		require.NoError(t, err)
		m.lang = langZH
		if withTL {
			m.AttachTimeline(tl)
		}
		m.width, m.height = 150, 30

		for step := 0; step < 3; step++ {
			v := ansi.Strip(m.View())
			lines := strings.Split(v, "\n")
			require.Len(t, lines, m.height, "withTL=%v step=%d should fill viewport", withTL, step)

			require.True(t, strings.HasPrefix(lines[0], "文件: "), "line0: %q", lines[0])
			require.Contains(t, lines[0], "layout.collapsed")
			require.True(t, strings.HasPrefix(lines[1], "当前选中: "), "line1: %q", lines[1])
			require.True(t, strings.HasPrefix(lines[2], "调用路径: "), "line2: %q", lines[2])
			require.True(t, strings.HasPrefix(lines[3], "---"), "line3: %q", lines[3])

			// Last 3 lines: 状态, 时间轴, 系统
			statusIdx := len(lines) - 3
			tlIdx := len(lines) - 2
			sysIdx := len(lines) - 1

			require.Contains(t, lines[sysIdx], "系统: 视图(v);")
			require.Contains(t, lines[sysIdx], "切CPU(c);")
			require.Contains(t, lines[sysIdx], "en(l);")
			require.Contains(t, lines[sysIdx], "退出(q);")

			require.True(t, strings.HasPrefix(lines[tlIdx], "时间轴: 步长(1/2/3);"), "timeline line: %q", lines[tlIdx])
			require.Contains(t, lines[tlIdx], "左([);")
			require.Contains(t, lines[tlIdx], "右(]);")
			require.Contains(t, lines[tlIdx], "调左/右(tab);")
			require.NotContains(t, lines[tlIdx], "切CPU(c)")

			require.True(t, strings.HasPrefix(lines[statusIdx], "状态:"), "status line: %q", lines[statusIdx])
			if withTL {
				require.Contains(t, lines[statusIdx], "时间范围: ")
				require.Contains(t, lines[statusIdx], "步长: 粗/标/细;")
				require.Contains(t, lines[statusIdx], "CPU: 全部;")
				// Above status line: bracket line with [ and ], and top separator + histogram + ticks
				bracketLine := lines[statusIdx-tlBarLines+2]
				require.Contains(t, bracketLine, "[")
				require.Contains(t, bracketLine, "]")
				sepLine := lines[statusIdx-tlBarLines]
				require.True(t, len(sepLine) >= m.width-1 && strings.Trim(sepLine, "-") == "", "separator line above histogram: %q", sepLine)
			}
			m.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
		}
	}
}

func TestTUILayoutLongPathTruncatedFixedTwoLinesAndCopy(t *testing.T) {
	rootN := &Node{Label: "svc", Level: 1, Value: 22}
	a := &Node{Label: strings.Repeat("VeryLongCppTemplateFunctionName<int, std::vector<unsigned char>>", 2), Level: 2, Value: 20, Self: 1, Parent: rootN}
	b := &Node{Label: strings.Repeat("LeafFunction<SomeType>", 4), Level: 3, Value: 18, Self: 18, Parent: a}
	rootN.Children = []*Node{a}
	a.Children = []*Node{b}

	for _, w := range []int{60, 80, 120, 200} {
		var buf strings.Builder
		m := &Model{summary: "test", width: w, height: 24, visible: treeNodes{rootN, a, b}, tree: treeNodes{rootN, a, b}, cursor: 2, clipOut: &buf, lang: langZH}
		v := m.View()
		lines := strings.Split(v, "\n")
		require.Len(t, lines, 24)
		require.Equal(t, "文件: ", string([]rune(lines[0])[:len([]rune("文件: "))]))
		require.True(t, strings.HasPrefix(lines[1], "当前选中: "), "line1: %q", lines[1])
		require.Contains(t, lines[1], "value: 18  self: 18", "stats must always remain visible on line 2: %q", lines[1])
		require.True(t, strings.HasPrefix(lines[2], "调用路径: svc > "), "line2: %q", lines[2])
		require.Len(t, m.renderHeader(), 4)
		if w < 200 {
			require.Contains(t, lines[2], "...", "long path must be truncated with ... on width %d", w)
			require.True(t, strings.HasSuffix(lines[2], "..."))
		}

		buf.Reset()
		press(m, tea.KeyRunes, "p")
		wantFull := "svc > " + a.Label + " > " + b.Label
		require.Equal(t, wantFull, m.lastCopied)
		require.Contains(t, m.copyNotice, "已复制完整路径")
		seq := buf.String()
		require.Contains(t, seq, "\x1b]52;c;")
		require.Contains(t, seq, base64.StdEncoding.EncodeToString([]byte(wantFull))[:24])
		require.NotContains(t, m.lastCopied, "...", "copied path must be full untruncated")

		press(m, tea.KeyRunes, "j")
		require.Equal(t, "", m.copyNotice)
	}
}

func TestTUISelectedValueTracksCPUAndWindow(t *testing.T) {
	tl := &Timeline{
		T0:     0,
		T1:     int64(10 * time.Second),
		Stacks: []string{"app;main;hot", "app;main;cold", "app;main;lateOnly"},
	}
	// CPU 0: 80 samples of hot (first half), 20 of cold (second half).
	// CPU 1: 10 samples of hot (first half), 40 of cold (second half).
	for i := 0; i < 8; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(time.Second), CPU: 0, StackID: 0})
	}
	for i := 0; i < 2; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(5+i) * int64(time.Second), CPU: 0, StackID: 1})
	}
	for i := 0; i < 1; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(time.Second), CPU: 1, StackID: 0})
	}
	for i := 0; i < 4; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(5+i) * int64(time.Second), CPU: 1, StackID: 1})
	}
	// lateOnly appears ONLY at 9s on CPU 1.
	tl.Samples = append(tl.Samples, TimelineSample{Off: int64(9 * time.Second), CPU: 1, StackID: 2})

	m := &Model{summary: "test", width: 110, height: 30, lang: langZH}
	m.AttachTimeline(tl)
	// Select 'hot' node (children sorted alphabetically: cold first, hot second)
	m.moveVertical(1)          // main
	m.moveVertical(1)          // cold (first child of main)
	press(m, tea.KeyRight, "") // move right to hot (sibling)
	selPathBefore := m.selectedFrameLabels()
	require.Equal(t, []string{"app", "main", "hot"}, selPathBefore)
	require.Contains(t, ansi.Strip(m.View()), "当前选中: hot")
	require.Contains(t, ansi.Strip(m.View()), "value: 9")
	// step 1 coarse is 800/50=16 buckets out of 800 -> 0.2s step for 10s span.
	// Move selection window to first half only [0..399]:
	m.tlLo, m.tlHi = 0, 399
	m.applyTimelineWindow()
	require.Equal(t, selPathBefore, m.selectedFrameLabels(), "selection should survive time window change")
	require.Contains(t, ansi.Strip(m.View()), "value: 6")

	// Select lateOnly in full window (lateOnly appears at 9s), then narrow to first half (0 samples):
	// selection must stay on lateOnly with value: 0, and recover to value: 1 when returning.
	m.tlLo, m.tlHi = 0, m.tlBuckets-1
	m.applyTimelineWindow()
	m.restoreSelectedByLabels([]string{"app", "main", "lateOnly"})
	require.Equal(t, []string{"app", "main", "lateOnly"}, m.selectedFrameLabels())
	require.Contains(t, ansi.Strip(m.View()), "value: 1")
	m.tlLo, m.tlHi = 0, 399
	m.applyTimelineWindow()
	require.Equal(t, []string{"app", "main", "lateOnly"}, m.selectedFrameLabels(), "selection must stay on lateOnly even when it has 0 samples")
	require.Contains(t, ansi.Strip(m.View()), "当前选中: lateOnly")
	require.Contains(t, ansi.Strip(m.View()), "value: 0")
	m.tlLo, m.tlHi = 0, 799
	m.applyTimelineWindow()
	require.Equal(t, []string{"app", "main", "lateOnly"}, m.selectedFrameLabels(), "lateOnly selection must recover when samples return")
	require.Contains(t, ansi.Strip(m.View()), "value: 1")

	// Restore hot selection for CPU filter checks.
	m.restoreSelectedByLabels(selPathBefore)
	m.tlLo, m.tlHi = 0, 799
	m.applyTimelineWindow()

	// Full window + switch CPUs.
	m.tlLo, m.tlHi = 0, 799
	m.applyTimelineWindow()
	press(m, tea.KeyRunes, "c") // CPU 0
	require.Equal(t, selPathBefore, m.selectedFrameLabels())
	require.Contains(t, ansi.Strip(m.View()), "value: 8")
	press(m, tea.KeyRunes, "c") // CPU 1 (hot has 1 sample)
	require.Equal(t, selPathBefore, m.selectedFrameLabels())
	require.Contains(t, ansi.Strip(m.View()), "value: 1")
	press(m, tea.KeyRunes, "c") // back to all CPUs
	require.Equal(t, selPathBefore, m.selectedFrameLabels())
}

func TestTimelineBarColorsBlueInsideWhiteOutside(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)

	tl := &Timeline{T0: 0, T1: int64(10 * time.Second), Stacks: []string{"app;f"}}
	for i := 0; i < 100; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(100*time.Millisecond), CPU: 0, StackID: 0})
	}
	m := &Model{width: 100, height: 30}
	m.AttachTimeline(tl)
	m.tlLo, m.tlHi = 200, 599 // middle 50% selected (buckets 200..599 of 800)
	m.applyTimelineWindow()

	lines := strings.Split(m.renderTimelineBars(), "\n")
	require.Len(t, lines, 5)
	sep, hist, bracket := lines[0], lines[1], lines[2]

	// Each line must contain white color (255) and blue color (38;5;39 or 39) sequences.
	for _, ln := range []string{sep, hist, bracket} {
		require.Contains(t, ln, "255", "unselected part must be white (255)")
		require.True(t, strings.Contains(ln, "38;5;39"), "selected part must be blue (39): %q", ln)
	}

	// Bracket line plain positions: [ and ] mark boundaries, outside chars are '-', inside are '='
	plainBracket := ansi.Strip(bracket)
	lb := strings.Index(plainBracket, "[")
	rb := strings.Index(plainBracket, "]")
	require.Equal(t, 25, lb) // 200/800 * 100 = 25
	require.Equal(t, 74, rb) // 600/800 * 100 - 1 = 74
	require.Equal(t, strings.Repeat("-", 25)+"["+strings.Repeat("=", 48)+"]"+strings.Repeat("-", 25), plainBracket)

	// Separator line colored blue region length matches the selected column span
	// First segment is white '-'*25, second blue '-'*50, third white '-'*25
	// Parse character-by-character tracking active color mode (blue 39 vs white 255).
	colorsAt := func(line string) []string {
		out := []string{}
		cur := "none"
		for i := 0; i < len(line); {
			if line[i] == '\x1b' {
				j := strings.IndexByte(line[i:], 'm')
				code := line[i : i+j+1]
				if strings.Contains(code, "38;5;39") {
					cur = "blue"
				} else if strings.Contains(code, "38;5;255") {
					cur = "white"
				}
				i += j + 1
				continue
			}
			out = append(out, cur)
			_, w := utf8.DecodeRuneInString(line[i:])
			i += w
		}
		return out
	}
	sc := colorsAt(sep)
	require.Len(t, sc, 100)
	for i := 0; i < 25; i++ {
		require.Equal(t, "white", sc[i], "col %d outside selection should be white", i)
	}
	for i := 25; i < 75; i++ {
		require.Equal(t, "blue", sc[i], "col %d inside selection should be blue", i)
	}
	for i := 75; i < 100; i++ {
		require.Equal(t, "white", sc[i], "col %d outside selection should be white", i)
	}
	// Bracket line colors align identically with separator line columns.
	bc := colorsAt(bracket)
	require.Equal(t, sc, bc, "bracket line color spans must match separator line exactly")
	// Histogram colored bars (ignoring leading space) align on their 98-column span.
	hc := colorsAt(strings.TrimPrefix(hist, " "))
	require.Len(t, hc, 98)
}

func TestSVGTemplateLayoutOrderAndResponsive(t *testing.T) {
	svgLine := svgTemplate[:strings.IndexByte(svgTemplate, '\n')]
	require.Contains(t, svgLine, `width="100%"`)
	require.NotContains(t, svgLine, `width="__SVG_WIDTH__"`)
	framesPos := strings.Index(svgTemplate, `<g id="pc-frames">`)
	tlPos := strings.Index(svgTemplate, `<g id="pc-timebar"`)
	cpuPos := strings.Index(svgTemplate, `<g id="cpu-fixed-panel"`)
	require.Greater(t, framesPos, 0)
	require.Greater(t, tlPos, framesPos, "timebar must come after flamegraph frames")
	require.Greater(t, cpuPos, tlPos, "cpu panel group must come after timebar")

	// Timeline and CPU panel are pinned together to viewport bottom and never follow flamegraph height.
	require.Contains(t, svgTemplate, "ty = cy - gap - tlH")
	require.Contains(t, svgTemplate, "tlEl.setAttribute(\"transform\"")
	require.NotContains(t, svgTemplate, "tlY = nodeYTop", "timebar must not be positioned by flamegraph bottom")

	// Verify zoom render updates both rect and text coordinates.
	idxX := strings.Index(svgTemplate, `txt.setAttribute("x"`)
	require.Greater(t, idxX, 0)

	// Top-of-SVG selected + path info with wrapping (never truncated).
	require.Contains(t, svgTemplate, "\n__INFO_SVG__\n")
	require.Contains(t, svgTemplate, `pcFillGroupLines("pc-selected-group"`)
	require.Contains(t, svgTemplate, `pcFillGroupLines("pc-path-group"`)
	require.Contains(t, svgTemplate, `"selected: " + PC.names[i]`)
	require.Contains(t, svgTemplate, `parts.join(" > ")`)
	require.NotContains(t, svgTemplate, `pathFull.slice(`)
	require.Contains(t, svgTemplate, `92 + infoLines * 15`)
}
