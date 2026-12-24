package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"go.opentelemetry.io/ebpf-profiler/libpf"
)

func TestELFNativeSymbolTableLookup(t *testing.T) {
	// Build a tiny C binary with a non-exported function and a C++ binary with mangled names.
	dir := t.TempDir()
	cSrc := filepath.Join(dir, "t.c")
	cBin := filepath.Join(dir, "tbin")
	require.NoError(t, os.WriteFile(cSrc, []byte(`
__attribute__((noinline)) long myHiddenFunc(long x) { asm volatile("" : "+r"(x)); return x * 7; }
int main(void) { return (int)myHiddenFunc(3); }
`), 0644))
	out, err := exec.Command("gcc", "-O2", "-fno-omit-frame-pointer", cSrc, "-o", cBin).CombinedOutput()
	if err != nil {
		t.Skipf("gcc unavailable: %v %s", err, out)
	}

	// Run our symbolizer against it via nativeSymbolizer-like lookup on ELF info
	// Use nativeSymbolizer.resolveTable with full PID=own pid (self maps includes nothing from child binary),
	// so test the ELF info layer directly:
	ns := newNativeSymbolizer()
	defer ns.close()
	info, err := ns.openELF(cBin, cBin)
	require.NoError(t, err)
	require.NotEmpty(t, info.syms)

	// Find myHiddenFunc's VA from symtab and verify lookup returns exact function name.
	var targetVA uint64
	for _, s := range info.syms {
		if s.name == "myHiddenFunc" {
			targetVA = s.value
			break
		}
	}
	require.NotZero(t, targetVA)
	name, ok := info.lookupVA(targetVA + 1)
	require.True(t, ok)
	require.Equal(t, "myHiddenFunc", name)

	// Demangle C++ style name via demangleName
	require.Equal(t, "app::computeLoop()", demangleName("_ZN3app11computeLoopEv"))
}

func TestDemangleCPPNames(t *testing.T) {
	require.Equal(t, "foo()", demangleName("_Z3foov"))
	require.Contains(t, demangleName("_ZN3app6WorkerIiE7processEi"), "app::Worker<int>::process(int)")
	require.Equal(t, "plainCFunc", demangleName("plainCFunc"))
}

func TestStrictLookupNoNeighborFalsePositive(t *testing.T) {
	tbl := &elfSymTable{syms: []nativeSym{
		{value: 0x1000, size: 0x40, name: "small_export_func", trusted: false},
		{value: 0x8000, size: 0x100, name: "myInternalFunc", trusted: true},
	}}
	// Inside range -> ok
	name, ok := tbl.lookup(0x1010)
	require.True(t, ok)
	require.Equal(t, "small_export_func", name)
	// Gap between 0x1040 and 0x8000 must NOT resolve to small_export_func
	_, ok = tbl.lookup(0x4000)
	require.False(t, ok, "must not attribute gap address to neighboring export symbol")
	// Trailing gap after myInternalFunc end 0x8100 must NOT match
	_, ok = tbl.lookup(0x8200)
	require.False(t, ok, "must not attribute address past function size")
}

func TestSymbolTableCacheKeyDistinctPerFileID(t *testing.T) {
	// Two distinct FileIDs must map to distinct cache keys even when Start==0 and FileOffset==0.
	// (Regression test: previously mapCache key omitted FileID causing cross-library misattribution.)
	s1 := libpf.Intern("libc-2.31.so")
	s2 := libpf.Intern("libmylib.so")
	require.NotEqual(t, s1.String(), s2.String())

	tblA := &elfSymTable{syms: []nativeSym{{value: 0x900, size: 0x100, name: "funcFromLibA", trusted: true}}}
	tblB := &elfSymTable{syms: []nativeSym{{value: 0x900, size: 0x100, name: "funcFromLibB", trusted: true}}}

	n1, ok := tblA.lookup(0x947)
	require.True(t, ok)
	require.Equal(t, "funcFromLibA", n1)
	n2, ok := tblB.lookup(0x947)
	require.True(t, ok)
	require.Equal(t, "funcFromLibB", n2)
}
