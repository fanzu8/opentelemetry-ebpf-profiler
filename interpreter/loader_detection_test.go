// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package interpreter_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/ebpf-profiler/host"
	"go.opentelemetry.io/ebpf-profiler/interpreter"
	golang "go.opentelemetry.io/ebpf-profiler/interpreter/go"
	"go.opentelemetry.io/ebpf-profiler/interpreter/golabels"
	"go.opentelemetry.io/ebpf-profiler/interpreter/python"
	"go.opentelemetry.io/ebpf-profiler/libpf/pfelf"
	"go.opentelemetry.io/ebpf-profiler/nativeunwind/elfunwindinfo"
	"go.opentelemetry.io/ebpf-profiler/process"
)

func makeLoaderInfo(t *testing.T, path string) *interpreter.LoaderInfo {
	t.Helper()
	elfRef := pfelf.NewReference(path, process.New(1, 1))
	t.Cleanup(elfRef.Close)
	return interpreter.NewLoaderInfo(host.FileID(12345), elfRef)
}

func TestNewGopclntabNonGoBinary(t *testing.T) {
	// /proc/self/exe of a test binary is Go; use testdata/without-debug-syms (C binary) built via cc
	// or a generated non-ELF ELF file. Build a tiny C binary if cc is available, else skip.
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("cc not available")
	}
	dir := t.TempDir()
	cSrc := filepath.Join(dir, "a.c")
	require.NoError(t, os.WriteFile(cSrc, []byte("int main(void){return 0;}\n"), 0644))
	cBin := filepath.Join(dir, "a.out")
	require.NoError(t, exec.Command("cc", cSrc, "-o", cBin).Run())

	ef, err := pfelf.Open(cBin)
	require.NoError(t, err)
	defer ef.Close()

	g, err := elfunwindinfo.NewGopclntab(ef)
	assert.Nil(t, g, "NewGopclntab must return nil *Gopclntab for non-Go binary")
	assert.ErrorIs(t, err, elfunwindinfo.ErrNotGoBinary,
		"NewGopclntab must never return (nil, nil) for non-Go binaries")
}

func TestGoLoaderSkipsSharedLibrariesAndOldVersions(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "p")
	require.NoError(t, os.MkdirAll(srcDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "main.go"),
		[]byte("package main\nimport \"C\"\n//export Foo\nfunc Foo() {}\nfunc main() {}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module p\ngo 1.24\n"), 0644))

	sharedSo := filepath.Join(dir, "libp.so")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", sharedSo, "./p")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=1", "GOCACHE="+filepath.Join(dir, "gocache"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("c-shared build not supported on host: %s", string(out))
	}

	li := makeLoaderInfo(t, sharedSo)
	gd, err := golang.Loader(nil, li)
	require.NoError(t, err)
	assert.Nil(t, gd, "golang.Loader must not attach to shared libraries")

	ld, err := golabels.Loader(nil, li)
	require.NoError(t, err)
	assert.Nil(t, ld, "golabels.Loader must not attach to shared libraries")
}

func TestPythonLoaderSkipsUnsupportedVersionWithoutError(t *testing.T) {
	py27 := "/usr/bin/python2.7"
	if _, err := os.Stat(py27); err != nil {
		t.Skip("python2.7 not present on host")
	}
	li := makeLoaderInfo(t, py27)
	d, err := python.Loader(nil, li)
	require.NoError(t, err, "unsupported Python 2.7 should be skipped silently, not logged as an error")
	assert.Nil(t, d)
}

func TestPythonLoaderNonPython(t *testing.T) {
	li := makeLoaderInfo(t, "/bin/ls")
	d, err := python.Loader(nil, li)
	require.NoError(t, err)
	assert.Nil(t, d)
}
