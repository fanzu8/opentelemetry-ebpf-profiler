package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewCaptureReporterOutputPreflight(t *testing.T) {
	dir := t.TempDir()
	validOut := filepath.Join(dir, "existing.collapsed")
	originalContent := "php;main 5\n"
	require.NoError(t, os.WriteFile(validOut, []byte(originalContent), 0644))

	// Valid path: preflight succeeds and existing file is NOT truncated yet.
	rep, err := newCaptureReporter(nil, nil, "", nil, "", validOut, "")
	require.NoError(t, err)
	defer rep.sym.close()
	// Before capture finishes (Close/Flush), the pre-existing file must remain intact.
	got, err := os.ReadFile(validOut)
	require.NoError(t, err)
	require.Equal(t, originalContent, string(got), "existing output must not be truncated before capture")

	// Invalid directory: preflight fails immediately with error.
	_, err = newCaptureReporter(nil, nil, "", nil, "", filepath.Join(dir, "no_such_dir", "out.col"), "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot write --output")

	// Invalid jsonl directory also fails fast.
	_, err = newCaptureReporter(nil, nil, "", nil, "", validOut, filepath.Join(dir, "no_such_jsonl_dir", "ev.jsonl"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot open --jsonl")

	// Output path is an existing directory -> preflight write probe fails.
	_, err = newCaptureReporter(nil, nil, "", nil, "", dir, "")
	require.Error(t, err)
}

func TestReserveUniquePathSuffix(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "profile.collapsed")
	require.NoError(t, os.WriteFile(p, []byte("a;b 1\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "profile.1.collapsed"), []byte("a;b 1\n"), 0644))

	reserved := map[string]bool{}
	got, err := reserveUniquePath(p, reserved)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "profile.2.collapsed"), got)

	// Second reservation in the same batch must skip .2 -> .3
	got2, err := reserveUniquePath(p, reserved)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "profile.3.collapsed"), got2)

	// SVG keeps its .svg extension so browsers render it instead of showing XML text
	svg := filepath.Join(dir, "vscode.svg")
	require.NoError(t, os.WriteFile(svg, []byte("<svg/>"), 0644))
	svgGot, err := reserveUniquePath(svg, reserved)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "vscode.1.svg"), svgGot)
	require.Equal(t, ".svg", filepath.Ext(svgGot))

	// Fresh non-existing path stays as-is
	pNew := filepath.Join(dir, "fresh.svg")
	gotNew, err := reserveUniquePath(pNew, reserved)
	require.NoError(t, err)
	require.Equal(t, pNew, gotNew)
}

func TestNumberedPath(t *testing.T) {
	require.Equal(t, "a/vscode.1.svg", numberedPath("a/vscode.svg", 1))
	require.Equal(t, "ev.2.jsonl", numberedPath("ev.jsonl", 2))
	require.Equal(t, "noext.3", numberedPath("noext", 3))
	require.Equal(t, ".hidden.1", numberedPath(".hidden", 1))
}
