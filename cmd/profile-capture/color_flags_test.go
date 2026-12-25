package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCLIShortFlagsAndColorScheme(t *testing.T) {
	// Save and restore global flag.CommandLine for helper subprocesses (each runs in a fresh process anyway).
	_ = flag.CommandLine

	dir := t.TempDir()
	col := filepath.Join(dir, "sample.collapsed")
	require.NoError(t, os.WriteFile(col, []byte("svc;main;foo 20\nsvc;main;bar 10\nother;run;bar 5\n"), 0644))

	runMain := func(args ...string) (string, error) {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestMainHelperProcess$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "GO_WANT_MAIN_HELPER=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. -cs shorthand with g / grafana and f / fire produce different SVG colors
	outF := filepath.Join(dir, "f.svg")
	outG := filepath.Join(dir, "g.svg")
	out, err := runMain("--svg", outF, col, "-cs", "f")
	require.NoError(t, err, out)
	out, err = runMain("--svg", outG, col, "-cs", "g")
	require.NoError(t, err, out)
	require.Contains(t, out, "wrote")

	sf, err := os.ReadFile(outF)
	require.NoError(t, err)
	sg, err := os.ReadFile(outG)
	require.NoError(t, err)
	require.NotEqual(t, string(sf), string(sg), "-cs f and -cs g must produce different SVG content")

	// Extract flamegraph node fill colors (<g class="fnode">) from both SVGs.
	fillsOf := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, seg := range strings.Split(s, `<g class="fnode"`)[1:] {
			end := strings.Index(seg, "</g>")
			if end < 0 {
				end = len(seg)
			}
			seg = seg[:end]
			for _, p := range strings.Split(seg, ` fill="`)[1:] {
				m[strings.SplitN(p, `"`, 2)[0]] = true
			}
		}
		return m
	}
	mf, mg := fillsOf(string(sf)), fillsOf(string(sg))
	require.NotEmpty(t, mf)
	require.NotEmpty(t, mg)
	overlap := 0
	for k := range mf {
		if mg[k] {
			overlap++
		}
	}
	require.LessOrEqual(t, overlap, len(mf)/2, "fire vs grafana flamegraph fills must differ (mf=%v, mg=%v)", mf, mg)

	// 2. Invalid color scheme value must exit non-zero with clear error
	_, err = runMain("--svg", filepath.Join(dir, "bad.svg"), col, "-cs", "rainbow")
	require.Error(t, err, "invalid -cs value must cause non-zero exit")

	// 3. Verify -P and -j flags are registered and accepted by reorderFlagsFirst + flag package
	// Test reorderFlagsFirst moves -P and -j (with their values) before positional args.
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	_ = flag.String("process", "", "")
	_ = flag.String("P", "", "")
	_ = flag.String("jsonl", "", "")
	_ = flag.String("j", "", "")
	_ = flag.Bool("tui", false, "")
	_ = flag.String("svg", "", "")
	_ = flag.String("S", "", "")
	_ = flag.String("color-scheme", "", "")
	_ = flag.String("cs", "", "")
	_ = flag.Bool("include-self", false, "")
	_ = flag.Bool("incs", false, "")
	_ = flag.Bool("no-kernel-version-check", false, "")
	_ = flag.Bool("nokvc", false, "")
	reordered := reorderFlagsFirst([]string{"input.collapsed", "-P", "php", "-j", "ev.jsonl", "--process", "nginx"})
	require.Equal(t, []string{"-P", "php", "-j", "ev.jsonl", "--process", "nginx", "input.collapsed"}, reordered)
	// New shorthands: -cs takes a value, -S takes a value, -incs/-nokvc are booleans.
	reordered2 := reorderFlagsFirst([]string{"in.collapsed", "-cs", "g", "-S", "out.svg", "-incs", "-nokvc"})
	require.Equal(t, []string{"-cs", "g", "-S", "out.svg", "-incs", "-nokvc", "in.collapsed"}, reordered2)
}

func TestMainHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MAIN_HELPER") != "1" {
		return
	}
	for i, a := range os.Args {
		if a == "--" {
			os.Args = append([]string{os.Args[0]}, os.Args[i+1:]...)
			break
		}
	}
	main()
	os.Exit(0)
}
