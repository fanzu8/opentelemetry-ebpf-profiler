package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestParseCollapsedAndModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.collapsed")
	content := "php;main;fib;fib 30\nphp;main;fib 20\npython;<module>;fib 10\n\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0644))

	entries, lines, err := ParseCollapsed(path)
	require.NoError(t, err)
	require.Equal(t, 3, lines)
	require.Equal(t, int64(30), entries["php;main;fib;fib"])
	require.Equal(t, int64(20), entries["php;main;fib"])

	m, err := BuildModelFromCollapsed(t.Context(), path)
	require.NoError(t, err)
	require.NotNil(t, m)
	m.lang = langZH
	require.Contains(t, m.summary, "sample.collapsed")
	require.Contains(t, m.summary, "stacks=3")

	// Render graph view
	m.width, m.height = 120, 30
	view := m.View()
	require.Contains(t, ansi.Strip(view), "当前选中:")
	require.Contains(t, ansi.Strip(view), "文件: sample.collapsed")
	require.Contains(t, ansi.Strip(view), "sample.collapsed")
	require.LessOrEqual(t, len(strings.Split(strings.TrimSuffix(view, "\n"), "\n")), m.height)

	// Cycle to list view and Top Table
	press(m, tea.KeyRunes, "v")
	require.Equal(t, viewFrames, m.view)
	require.Contains(t, ansi.Strip(m.View()), "php")

	press(m, tea.KeyRunes, "v")
	require.Equal(t, viewTopTable, m.view)
	ttView := ansi.Strip(m.View())
	require.Contains(t, ttView, "视图=Top")
	require.Contains(t, ttView, "fib")

	// Top table enter -> search exact function
	press(m, tea.KeyEnter, "")
	require.Equal(t, viewFrames, m.view)
	require.Equal(t, "fib", m.lastSearch)

	// Reset root & search
	press(m, tea.KeyRunes, "r")
	require.Equal(t, viewGraph, m.view)
	press(m, tea.KeyRunes, "/")
	for _, r := range "fib" {
		press(m, tea.KeyRunes, string(r))
	}
	press(m, tea.KeyEnter, "")
	require.Equal(t, "fib", m.lastSearch)
	require.NotEmpty(t, m.matches)

	// Zoom into matched node then back
	press(m, tea.KeyEnter, "")
	press(m, tea.KeyBackspace, "")
	require.NotNil(t, m.tree.root())

	// Quit
	press(m, tea.KeyRunes, "q")
	require.True(t, m.quitting)
}

func press(m *Model, k tea.KeyType, s string) {
	updated, _ := m.Update(tea.KeyMsg{Type: k, Runes: []rune(s)})
	*m = updated.(Model)
}

func TestCollapsedErrors(t *testing.T) {
	_, _, err := ParseCollapsed("/nonexistent/file.collapsed")
	require.Error(t, err)

	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.collapsed")
	require.NoError(t, os.WriteFile(bad, []byte("onlyframeswithoutcount\n"), 0644))
	_, _, err = ParseCollapsed(bad)
	require.Error(t, err)
}

func TestTopTableWeightsNonRecursiveTotal(t *testing.T) {
	tree := NewStackTree(t.Context())
	require.NoError(t, tree.Add([]string{"svc", "fib", "fib"}, 10))
	require.NoError(t, tree.Add([]string{"svc", "fib"}, 5))
	require.NoError(t, tree.Add([]string{"svc", "main"}, 20))

	m, err := tree.BuildProfileModel("samples", "")
	require.NoError(t, err)
	weights := map[string]functionWeights{}
	for _, r := range m.topTable.rows {
		weights[r.name] = r.weights
	}
	// fib appears in 10+5 = 15 samples total (not 30 from recursive nodes)
	require.Equal(t, int64(15), weights["fib"].total)
	// self of fib: 5 (inner fib has self 10 under 10-weight stack? inner fib self=10, outer fib leaf self=5)
	require.Equal(t, int64(15), weights["fib"].self)
	require.Equal(t, int64(20), weights["main"].total)
	require.Equal(t, int64(20), weights["main"].self)
}

func TestCollapsedViewLineWidths(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.collapsed")
	require.NoError(t, os.WriteFile(p, []byte("svc;aaa;bbb;bbb;ccc 10\nsvc;aaa;bbb 5\nsvc2;xxx 3\n"), 0644))
	m, err := BuildModelFromCollapsed(t.Context(), p)
	require.NoError(t, err)
	m.width, m.height = 100, 30
	for _, line := range strings.Split(strings.TrimSuffix(m.View(), "\n"), "\n") {
		stripped := ansi.Strip(line)
		require.LessOrEqual(t, ansi.StringWidth(stripped), 100)
		// ensure width-padded block does not overflow adjacent block with characters
		if strings.Contains(stripped, "svc2") {
			require.Equal(t, "svc", strings.TrimSpace(stripped[:strings.Index(stripped, "svc2")]), "line: %q", stripped)
		}
	}
	t.Log("\n" + m.View())
}

func TestFooterShortcutsVisible(t *testing.T) {
	tree := NewStackTree(t.Context())
	require.NoError(t, tree.Add([]string{"svc", "main", "fib"}, 10))
	m, err := tree.BuildProfileModel("samples", "")
	require.NoError(t, err)
	m.lang = langZH
	m.width, m.height = 100, 30
	view := m.View()
	lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
	require.LessOrEqual(t, len(lines), 30)
	require.Contains(t, strings.Join(lines, "\n"), "系统: 视图(v);")
}
