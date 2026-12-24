package tui

import (
	"fmt"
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
