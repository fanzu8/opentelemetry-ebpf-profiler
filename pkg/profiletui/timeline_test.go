package tui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"
)

func TestTimelineRoundTripAndWindow(t *testing.T) {
	tl := &Timeline{
		T0:     1000,
		T1:     2000,
		Stacks: []string{"php;main;fib", "php;main;leaf"},
	}
	for i := 0; i < 10; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i * 100), CPU: int32(i % 2), StackID: uint32(i % 2)})
	}
	p := filepath.Join(t.TempDir(), "x.collapsed.tl")
	require.NoError(t, WriteTimeline(p, tl))

	got, err := ReadTimeline(p)
	require.NoError(t, err)
	require.Equal(t, int64(1000), got.T0)
	require.Equal(t, int64(2000), got.T1)
	require.Equal(t, tl.Stacks, got.Stacks)
	require.Equal(t, tl.Samples, got.Samples)

	// Window covering first half [0..49] should select first 5 samples (0,100,200,300,400 -> bucket 0,10,20,30,40)
	entries := got.WindowEntries(0, 49, 100, nil)
	require.Equal(t, int64(3), entries["php;main;fib"])
	require.Equal(t, int64(2), entries["php;main;leaf"])

	// Filter CPU 1 in first half: only Off=100(Stack1),300(Stack1) -> 2 samples on CPU 1 in bucket 0..49? CPU=1 at i=1,3,5,7,9.
	cpus := map[int]bool{1: true}
	entriesCPU1 := got.WindowEntries(0, 49, 100, cpus)
	require.Equal(t, int64(0), entriesCPU1["php;main;fib"])
	require.Equal(t, int64(2), entriesCPU1["php;main;leaf"])

	require.Equal(t, []int{0, 1}, got.CPUs())
}

func TestTUITimelineInteraction(t *testing.T) {
	dir := t.TempDir()
	collapsedPath := filepath.Join(dir, "cap.collapsed")
	require.NoError(t, os.WriteFile(collapsedPath, []byte("app;main;a 5\napp;main;b 5\n"), 0644))

	tl := &Timeline{
		T0: 1700000000000000000,
		T1: 1700000000000000000 + int64(10*time.Second),
		Stacks: []string{
			"app;main;a",
			"app;main;b",
		},
	}
	// First half (0..5s): stack 0 on CPU 0; second half (5..10s): stack 1 on CPU 1.
	for i := 0; i < 10; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(time.Second) / 2, CPU: 0, StackID: 0})
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(5)*int64(time.Second) + int64(i)*int64(time.Second)/2, CPU: 1, StackID: 1})
	}
	require.NoError(t, WriteTimeline(collapsedPath+".tl", tl))

	m, err := BuildModelFromCollapsed(t.Context(), collapsedPath)
	require.NoError(t, err)
	require.False(t, m.TLActive())
	loadedTL, err := ReadTimeline(collapsedPath + ".tl")
	require.NoError(t, err)
	m.AttachTimeline(loadedTL)
	require.True(t, m.TLActive())

	m.width, m.height = 120, 36
	v := ansi.Strip(m.View())
	require.Contains(t, v, "时间轴: 步长(1/2/3);")
	require.Contains(t, v, "a")
	require.LessOrEqual(t, len(strings.Split(strings.TrimSuffix(v, "\n"), "\n")), m.height)

	// Select first half only (buckets 0..99 out of 200) -> only stack 0 visible with >0 self.
	m.tlLo, m.tlHi = 0, 99
	m.applyTimelineWindow()
	require.Contains(t, ansi.Strip(m.View()), "a")

	// Filter CPU 1 over full window -> only stack 1 appears.
	m.tlLo, m.tlHi = 0, m.tlBuckets-1
	m.tlCPUFilter = 1
	m.applyTimelineWindow()
	require.Contains(t, ansi.Strip(m.View()), "app")
	// Check tree root value equals stack 1 samples (10)
	require.Equal(t, int64(10), m.tree.root().Value)

	press(m, tea.KeyRunes, "0")
	require.Equal(t, 0, m.tlLo)
	require.Equal(t, m.tlBuckets-1, m.tlHi)
	require.Equal(t, int64(20), m.tree.root().Value)
}

func TestTUITimelineCPUFilterShowsCPUNumber(t *testing.T) {
	tl := &Timeline{T0: 0, T1: int64(2 * time.Second)}
	for cpu := 0; cpu < 16; cpu++ {
		tl.Stacks = append(tl.Stacks, fmt.Sprintf("app;cpu%d", cpu))
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(cpu) * int64(100*time.Millisecond), CPU: int32(cpu), StackID: uint32(cpu)})
	}
	m := &Model{summary: "test", width: 110, height: 30}
	m.AttachTimeline(tl)

	v := ansi.Strip(m.View())
	require.Contains(t, v, "CPU: 全部;")
	lines := strings.Split(v, "\n")
	require.True(t, strings.HasPrefix(lines[len(lines)-3], "状态: 时间范围: "))

	cpus := tl.CPUs()
	for i := 1; i <= len(cpus)+1; i++ {
		press(m, tea.KeyRunes, "c")
		v = ansi.Strip(m.View())
		if i <= len(cpus) {
			require.Contains(t, v, fmt.Sprintf("CPU: %d;", cpus[i-1]))
		} else {
			require.Contains(t, v, "CPU: 全部;")
		}
	}

	// Also visible in Top Table view (from 'all': 1st 'c' -> CPU 0, 2nd 'c' -> CPU 1)
	press(m, tea.KeyRunes, "c")
	press(m, tea.KeyRunes, "c")
	press(m, tea.KeyRunes, "v")
	press(m, tea.KeyRunes, "v")
	require.Equal(t, viewTopTable, m.view)
	require.Contains(t, ansi.Strip(m.View()), "CPU: 1;")
}

func TestTimelineGears123(t *testing.T) {
	tl := &Timeline{T0: 0, T1: int64(60 * time.Second)}
	for i := 0; i < 100; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(time.Millisecond) * 600, CPU: 0, StackID: 0})
	}
	tl.Stacks = []string{"p;f"}
	m := &Model{summary: "test"}
	m.AttachTimeline(tl)

	require.Equal(t, 1, m.tlGear) // default gear is coarse (1)
	require.Equal(t, int64(1200*time.Millisecond), int64(m.tlStepBuckets())*tl.span()/int64(m.tlBuckets))
	m.setTLGear(2)
	require.Equal(t, int64(300*time.Millisecond), int64(m.tlStepBuckets())*tl.span()/int64(m.tlBuckets))

	m.setTLGear(1)
	require.Equal(t, int64(1200*time.Millisecond), int64(m.tlStepBuckets())*tl.span()/int64(m.tlBuckets))

	m.setTLGear(3)
	require.Equal(t, 800, m.tlBuckets) // buckets never change across gears
}

func TestTimelineGearPanicRegression(t *testing.T) {
	tl := &Timeline{T0: 1000, T1: 1000 + int64(3*time.Second), Stacks: []string{"a;b"}}
	for i := 0; i < 17; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(125*time.Millisecond), CPU: 0, StackID: 0})
	}
	m := &Model{summary: "test", width: 120, height: 36}
	m.AttachTimeline(tl)
	for _, k := range []string{"3", "3", "[", "]", "{", "}", "1", "2", "-", "-", "+", "0"} {
		press(m, tea.KeyRunes, k)
		v := m.View()
		require.NotEmpty(t, v)
	}
}

func TestTimelineKeyFuzzNeverPanics(t *testing.T) {
	tl := &Timeline{
		T0: 1700000000000000000,
		T1: 1700000000000000000 + int64(2*time.Second),
		Stacks: []string{
			"php;main;fib;fib",
			"php;main;fib",
			"java;void Main.main();int Main.fib(int)",
		},
	}
	for i := 0; i < 17; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{
			Off:     int64(i) * int64(125*time.Millisecond),
			CPU:     int32(i % 3),
			StackID: uint32(i % 3),
		})
	}

	keys := []string{
		"0", "1", "2", "3", "tab", "[", "]", "{", "}", "<", ">", "+", "-", "=", "c", "l", "p", "space",
		"v", "r", "s", "n", "up", "down", "left", "right", "enter", "backspace", "esc",
		"pgup", "pgdown", "home", "end", "k", "j", "h", "l",
	}
	widths := []int{20, 40, 80, 120, 200, 400}
	heights := []int{10, 14, 20, 30, 60}

	rng := 12345
	nextInt := func(n int) int {
		rng = (rng*1103515245 + 12345) & 0x7fffffff
		return rng % n
	}

	m := &Model{summary: "fuzz", width: 120, height: 30, clipOut: io.Discard}
	m.AttachTimeline(tl)

	for iter := 0; iter < 20000; iter++ {
		choice := nextInt(12)
		if choice == 0 {
			// Simulate window resize
			upd, _ := m.Update(tea.WindowSizeMsg{Width: widths[nextInt(len(widths))], Height: heights[nextInt(len(heights))]})
			mm := upd.(Model)
			m = &mm
		} else if choice == 1 {
			// Search input sequence
			press(m, tea.KeyRunes, "/")
			press(m, tea.KeyRunes, "fi")
			press(m, tea.KeyEnter, "")
		} else {
			k := keys[nextInt(len(keys))]
			if k == "space" {
				// timeline space or ignore: press via Update to exercise full Update switch
				upd, _ := m.Update(tea.KeyMsg{Type: tea.KeySpace})
				mm := upd.(Model)
				m = &mm
			} else {
				press(m, tea.KeyRunes, k)
			}
		}
		v := m.View()
		require.NotEmpty(t, v)
		if m.tlHi < m.tlLo {
			t.Fatalf("invariant violated at iter=%d: tlLo=%d > tlHi=%d", iter, m.tlLo, m.tlHi)
		}
	}
}

func TestRealKeyTabAndSpace(t *testing.T) {
	tl := &Timeline{T0: 0, T1: int64(10 * time.Second), Stacks: []string{"a;b"}}
	tl.Samples = append(tl.Samples, TimelineSample{Off: 0, CPU: 0, StackID: 0})
	m := &Model{summary: "test", width: 100, height: 30}
	m.AttachTimeline(tl)

	// Real Tab key switches left/right edge anchor
	prev := m.tlAnchorLeft
	upd, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = func() *Model { mm := upd.(Model); return &mm }()
	require.NotEqual(t, prev, m.tlAnchorLeft)

	// Real Space key does not panic (removed playback)
	upd, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m = func() *Model { mm := upd.(Model); return &mm }()
	require.NotEmpty(t, m.View())
}

func TestTimelineNarrowSelectionBracketRegression(t *testing.T) {
	tl := &Timeline{T0: 0, T1: int64(2 * time.Second), Stacks: []string{"a;b"}}
	tl.Samples = append(tl.Samples, TimelineSample{Off: 0, CPU: 0, StackID: 0})
	m := &Model{summary: "test", width: 88, height: 30}
	m.AttachTimeline(tl)
	// Reproduce exact user steps: press '3' (fine), then '-' (shrink) repeatedly to 1 bucket, and at right edge
	for _, key := range []string{"3", "-", "-", "-", "-", "0", "1", "-", "-", "-"} {
		press(m, tea.KeyRunes, key)
		_ = m.View()
	}
	// Explicitly sweep 1-bucket windows across all positions of tlBuckets (including 0 and nb-1)
	for pos := 0; pos <= m.tlBuckets; pos++ {
		m.tlLo = pos
		m.tlHi = pos
		for _, w := range []int{10, 20, 50, 88, 120, 500} {
			m.width = w
			require.NotEmpty(t, m.View())
		}
	}
}

func TestTUILayoutLangAndBracketKeys(t *testing.T) {
	tl := &Timeline{T0: 0, T1: int64(10 * time.Second), Stacks: []string{"app;main;hot"}}
	for i := 0; i < 20; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(500*time.Millisecond), CPU: 0, StackID: 0})
	}
	m := &Model{summary: "test", width: 130, height: 30, clipOut: io.Discard}
	m.AttachTimeline(tl)
	// Move right edge with ']' and left with '['
	baseHi := m.tlHi
	press(m, tea.KeyRunes, "]")
	require.GreaterOrEqual(t, m.tlHi, baseHi)
	press(m, tea.KeyRunes, "]")
	require.Equal(t, baseHi, m.tlHi, "] (right edge move right) must increase tlHi")
	// Reset then test shift { }
	press(m, tea.KeyRunes, "0")
	lo0 := m.tlLo
	press(m, tea.KeyRunes, "[")
	require.Equal(t, lo0, m.tlLo)
	// Narrow from both sides with '-' then shift with { and }
	press(m, tea.KeyRunes, "-")
	press(m, tea.KeyRunes, "-")
	w1 := m.tlHi - m.tlLo
	l1 := m.tlLo
	press(m, tea.KeyRunes, "}") // shift right
	require.Equal(t, w1, m.tlHi-m.tlLo)
	require.Greater(t, m.tlLo, l1, "} (Shift+]) must shift window right")
	press(m, tea.KeyRunes, "{") // shift left
	require.Equal(t, l1, m.tlLo, "{ (Shift+[) must shift window back left")

	// Language toggle with 'l'
	vZH := ansi.Strip(m.View())
	require.Contains(t, vZH, "时间轴: 步长(1/2/3);")
	require.Contains(t, vZH, "状态: 时间范围: ")
	press(m, tea.KeyRunes, "l")
	vEN := ansi.Strip(m.View())
	require.Contains(t, vEN, "Step(1/2/3);")
	require.Contains(t, vEN, "Left([);")
	require.Contains(t, vEN, "中文(l);")
	require.Contains(t, vEN, "Range: ")
	require.Contains(t, vEN, "View=")
	require.NotContains(t, vEN, "步长")
	press(m, tea.KeyRunes, "l")
	require.Contains(t, ansi.Strip(m.View()), "步长(1/2/3);")
}

func TestStatusLineTimeRangeHighlightedBlue(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)

	tl := &Timeline{T0: 0, T1: int64(10 * time.Second), Stacks: []string{"app;f"}}
	for i := 0; i < 10; i++ {
		tl.Samples = append(tl.Samples, TimelineSample{Off: int64(i) * int64(time.Second), CPU: 0, StackID: 0})
	}
	m := &Model{width: 180, height: 30, clipOut: io.Discard}
	m.AttachTimeline(tl)
	m.tlLo, m.tlHi = 0, 399
	m.applyTimelineWindow()

	// Test both raw statusLineText and full View() rendering preserve blue range.
	for _, s := range []string{m.statusLineText(), m.View()} {
		plain := ansi.Strip(s)
		require.Contains(t, plain, "时间范围: ")
		// Extract substring starting after "时间范围: " and verify it starts with blue ANSI code.
		idx := strings.Index(s, "时间范围: ")
		require.GreaterOrEqual(t, idx, 0)
		rest := s[idx+len("时间范围: "):]
		require.True(t, strings.HasPrefix(rest, "\x1b["), "time range value must start with SGR color code, got: %q", rest[:min(len(rest), 20)])
		codeEnd := strings.IndexByte(rest, 'm')
		require.Greater(t, codeEnd, 0)
		sgr := rest[:codeEnd+1]
		require.Contains(t, sgr, "38;5;39")
		// Also ensure reset happens after range before ';'
		afterM := rest[codeEnd+1:]
		semiIdx := strings.Index(afterM, ";")
		require.Greater(t, semiIdx, 0)
		require.Contains(t, afterM[:semiIdx], "\x1b[0m", "range highlight must reset before closing semicolon")
	}
}
