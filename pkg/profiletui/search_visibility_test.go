package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestSearchLiveFeedbackAndNavigation(t *testing.T) {
	// Tree: root -> [foo -> bar -> baz, foorun -> other]
	rootN := &Node{Label: "root"}
	baz := &Node{Label: "baz"}
	bar := &Node{Label: "bar", Children: []*Node{baz}}
	foo := &Node{Label: "foo", Children: []*Node{bar}}
	other := &Node{Label: "other"}
	foorun := &Node{Label: "foorun", Children: []*Node{other}}
	rootN.Children = []*Node{foo, foorun}
	baz.Parent, bar.Parent, foo.Parent = bar, foo, rootN
	other.Parent, foorun.Parent = foorun, rootN
	rootN.Value, baz.Value, bar.Value, foo.Value = 10, 2, 2, 5
	rootN.Value = 10
	foorun.Value, other.Value = 5, 5
	baz.Self, other.Self = 2, 5

	m := &Model{width: 110, height: 24, clipOut: &strings.Builder{}}
	m.visible = treeNodes{rootN, foo, bar, baz, foorun, other}
	m.refreshMatches()
	m.view = viewGraph

	// Press '/' then type: live feedback in header, live matches computed.
	press(m, tea.KeyRunes, "/")
	require.True(t, m.searching)
	press(m, tea.KeyRunes, "ba")
	vTyping := ansi.Strip(m.View())
	require.Contains(t, vTyping, "Search(/): ba_")
	require.Contains(t, vTyping, "matches=2") // bar and baz both contain "ba"

	// Esc while typing cancels search completely.
	press(m, tea.KeyEsc, "")
	require.False(t, m.searching)
	require.Equal(t, "", m.lastSearch)
	require.Empty(t, m.matches)

	// Confirm search with Enter, then navigate with n / N, clear with esc.
	press(m, tea.KeyRunes, "/")
	press(m, tea.KeyRunes, "ba")
	press(m, tea.KeyEnter, "")
	require.False(t, m.searching)
	require.Equal(t, "bar", m.selectedNode().Label)
	press(m, tea.KeyRunes, "n")
	require.Equal(t, "baz", m.selectedNode().Label)
	press(m, tea.KeyRunes, "N")
	require.Equal(t, "bar", m.selectedNode().Label)
	vConfirmed := ansi.Strip(m.View())
	require.Contains(t, vConfirmed, "Search: ba; matches=2")

	// esc outside search input clears active search instead of quitting.
	press(m, tea.KeyEsc, "")
	require.False(t, m.quitting)
	require.Equal(t, "", m.lastSearch)

	// Esc with no active search quits.
	press(m, tea.KeyEsc, "")
	require.True(t, m.quitting)
}

func TestSearchFromNarrowLeafRevealsSubtreeInList(t *testing.T) {
	t.Run("subtree chain", func(t *testing.T) {
		// Regression for javaTimeNanos-like narrow branch: parent chain with 1 sample
		// must stay intact under list view and live search.
		rootN := &Node{Label: "total", Value: 4142}
		jt := &Node{Label: "os::javaTimeNanos()", Value: 1, Parent: rootN}
		clk := &Node{Label: "__clock_gettime", Value: 1, Parent: jt}
		vdso := &Node{Label: "linux-vdso.1.so+0xa18", Value: 1, Parent: clk}
		jt.Children = []*Node{clk}
		clk.Children = []*Node{vdso}
		rootN.Children = []*Node{jt}
		m := &Model{width: 120, height: 24, tree: treeNodes{rootN}}
		m.visible = treeNodes{rootN, jt, clk, vdso}
		m.view = viewFrames
		press(m, tea.KeyRunes, "/")
		press(m, tea.KeyRunes, "javaTimeNanos")
		press(m, tea.KeyEnter, "")
		v := ansi.Strip(m.View())
		require.Contains(t, v, "os::javaTimeNanos()")
	})
}
