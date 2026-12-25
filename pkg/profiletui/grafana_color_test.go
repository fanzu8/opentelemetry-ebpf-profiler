package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGrafanaMurmur3MatchesReference(t *testing.T) {
	vectors := map[string]uint32{
		"":                     0,
		"main":                 2910905616,
		"runtime":              513900473,
		"app":                  2039377815,
		"php":                  3168230390,
		"net/http.HandlerFunc": 1025452659,
		"foo/bar.Baz":          3807879228,
	}
	for in, want := range vectors {
		require.Equal(t, want, murmur3_32(in, 0), "input %q", in)
	}

	require.Equal(t, "main.", grafanaPackageName("main.main"))
	for _, label := range []string{"main.main", "runtime.goexit", "foo/bar.Handler", "long Func"} {
		c := grafanaBarColor(label)
		require.Regexp(t, "^#[0-9a-f]{6}$", c)
		fmt.Printf("  %q -> %s\n", label, c)
	}
}

func TestParseColorSchemeShorthandsAndStrict(t *testing.T) {
	for _, s := range []string{"fire", "f", "F", "Fire", " flame "} {
		cs, err := ParseColorSchemeStrict(s)
		require.NoError(t, err)
		require.Equal(t, ColorSchemeFire, cs)
	}
	for _, s := range []string{"grafana", "g", "G", "GRAFANA", "graf"} {
		cs, err := ParseColorSchemeStrict(s)
		require.NoError(t, err)
		require.Equal(t, ColorSchemeGrafana, cs)
	}
	for _, s := range []string{"xyz", "rainbow", "fire2"} {
		_, err := ParseColorSchemeStrict(s)
		require.Error(t, err, "scheme %q must be rejected", s)
	}
	// Empty defaults to grafana.
	cs, err := ParseColorSchemeStrict("")
	require.NoError(t, err)
	require.Equal(t, ColorSchemeGrafana, cs)

	// Extended flamegraph.pl palettes.
	extended := map[string]ColorScheme{
		"neon": ColorSchemeNeon, "pastel": ColorSchemePastel, "mem": ColorSchemeMem,
		"java": ColorSchemeJava, "red": ColorSchemeRed, "green": ColorSchemeGreen,
		"blue": ColorSchemeBlue, "aqua": ColorSchemeAqua, "yellow": ColorSchemeYellow,
		"purple": ColorSchemePurple, "orange": ColorSchemeOrange, "pink": ColorSchemePink,
	}
	for name, want := range extended {
		got, err := ParseColorSchemeStrict(name)
		require.NoError(t, err, "scheme %q", name)
		require.Equal(t, want, got)
		c := barHexColor(want, "main.main")
		require.Regexp(t, "^#[0-9a-f]{6}$", c, "scheme %q color", name)
	}
}

func TestRenderBlockRespectsSchemeRegardlessOfTERM(t *testing.T) {
	t.Setenv("TERM", "screen") // previously lipgloss stripped all colors here
	t.Setenv("NO_COLOR", "")

	m := &Model{lastSearch: "", matches: map[*Node]bool{}}
	labels := []string{"main.main", "app.handler", "pkg.Work", "runtime.goexit", "foo.bar"}
	bgSet := func(cs ColorScheme) map[string]bool {
		m.colorScheme = cs
		out := map[string]bool{}
		for _, l := range labels {
			n := &Node{Label: l, Value: 10}
			s := m.renderBlock(n, 30, false)
			// Must contain direct xterm-256 background SGR sequence (never stripped).
			require.Regexp(t, `\x1b\[48;5;\d+;38;5;\d+m`, s)
			idx := ansi256BgCode(barHexColor(cs, l))
			out[idx] = true
			require.True(t, strings.Contains(s, "\x1b["+idx+";"), "block SGR must use computed bg code %s: %q", idx, s)
		}
		return out
	}
	fireBgs := bgSet(ColorSchemeFire)
	grafBgs := bgSet(ColorSchemeGrafana)

	// Each scheme has >=3 distinct background colors across 5 labels.
	require.GreaterOrEqual(t, len(fireBgs), 3)
	require.GreaterOrEqual(t, len(grafBgs), 3)
	// Schemes should produce clearly different color palettes on average (limited overlap).
	overlap := 0
	for k := range fireBgs {
		if grafBgs[k] {
			overlap++
		}
	}
	require.LessOrEqual(t, overlap, 2, "fire and grafana background palettes should differ substantially, fire=%v graf=%v", fireBgs, grafBgs)

	// Selected block uses distinct deep blue (25) different from both schemes' main tones.
	sel := m.renderBlock(&Node{Label: "main.main"}, 30, true)
	require.Contains(t, sel, "48;5;25")
}
