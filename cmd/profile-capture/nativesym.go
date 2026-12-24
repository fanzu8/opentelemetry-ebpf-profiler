// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ianlancetaylor/demangle"

	"go.opentelemetry.io/ebpf-profiler/libpf"
)

type nativeSym struct {
	value   uint64
	size    uint64
	name    string
	trusted bool // from .symtab (function symbols have trustworthy boundaries)
}

type elfSymTable struct {
	syms []nativeSym
}

func (t *elfSymTable) lookup(addr uint64) (string, bool) {
	syms := t.syms
	if len(syms) == 0 {
		return "", false
	}
	i := sort.Search(len(syms), func(i int) bool { return syms[i].value > addr }) - 1
	if i < 0 {
		return "", false
	}
	// Strict range lookup: only match addr within [s.value, s.value+s.size)
	// (or within gap to next symbol when symbol is trusted .symtab with size==0).
	// Never attribute addresses in gaps to neighboring symbols.
	for j := i; j >= 0 && syms[j].value <= addr; j-- {
		s := syms[j]
		if j < i && syms[j].value != syms[i].value {
			break
		}
		if s.size > 0 {
			if addr < s.value+s.size {
				return demangleName(s.name), true
			}
			continue
		}
		if s.trusted && j+1 < len(syms) && addr < syms[j+1].value {
			return demangleName(s.name), true
		}
	}
	return "", false
}

func demangleName(name string) string {
	if strings.HasPrefix(name, "_Z") || strings.HasPrefix(name, "__Z") || strings.HasPrefix(name, "_R") {
		if d, err := demangle.ToString(name); err == nil && d != "" {
			return d
		}
	}
	return name
}

type elfInfo struct {
	syms []nativeSym
	// segOffToVA maps PT_LOAD segment file offset (page aligned) -> ELF vaddr (page aligned)
	segOffToVA map[uint64]uint64
}

func (e *elfInfo) lookupVA(va uint64) (string, bool) {
	return (&elfSymTable{syms: e.syms}).lookup(va)
}

type cachedELFInfo struct {
	elf   *elf.File
	info  *elfInfo
	size  int64
	mtime int64
}

type pidMapsEntry struct {
	text string
	at   time.Time
}

type nativeSymbolizer struct {
	mu       sync.Mutex
	cache    map[string]*cachedELFInfo // key: path:inode:mtime
	maps     map[int]pidMapsEntry
	mapCache map[string]mapCacheEntry
}

type mapCacheEntry struct {
	info *elfInfo // nil for unresolved (negative cache)
	at   time.Time
}

func newNativeSymbolizer() *nativeSymbolizer {
	return &nativeSymbolizer{
		cache:    make(map[string]*cachedELFInfo),
		maps:     make(map[int]pidMapsEntry),
		mapCache: make(map[string]mapCacheEntry),
	}
}

func (ns *nativeSymbolizer) close() {
	ns.mu.Lock()
	defer ns.mu.Unlock()
	for _, c := range ns.cache {
		if c.elf != nil {
			_ = c.elf.Close()
		}
	}
	ns.cache = make(map[string]*cachedELFInfo)
	ns.maps = make(map[int]pidMapsEntry)
	ns.mapCache = make(map[string]mapCacheEntry)
}

func (ns *nativeSymbolizer) openELF(key, path string) (*elfInfo, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	mtime := st.ModTime().UnixNano()
	realKey := fmt.Sprintf("%s:%d:%d", path, st.Size(), mtime)

	ns.mu.Lock()
	if c, ok := ns.cache[realKey]; ok {
		ns.mu.Unlock()
		return c.info, nil
	}
	ns.mu.Unlock()

	f, err := elf.Open(path)
	if err != nil {
		return nil, err
	}
	info := buildELFInfo(f)

	ns.mu.Lock()
	if exist, ok := ns.cache[realKey]; ok {
		ns.mu.Unlock()
		_ = f.Close()
		return exist.info, nil
	}
	if len(ns.cache) >= 128 {
		for k, old := range ns.cache {
			if old.elf != nil {
				_ = old.elf.Close()
			}
			delete(ns.cache, k)
			break
		}
	}
	ns.cache[realKey] = &cachedELFInfo{elf: f, info: info, size: st.Size(), mtime: mtime}
	ns.mu.Unlock()
	return info, nil
}

func buildELFInfo(f *elf.File) *elfInfo {
	seen := make(map[uint64]nativeSym, 4096)
	add := func(symbols []elf.Symbol, err error, prefer bool, trusted bool) {
		if err != nil {
			return
		}
		for _, s := range symbols {
			typ := elf.ST_TYPE(s.Info)
			if typ != elf.STT_FUNC && typ != elf.STT_GNU_IFUNC {
				continue
			}
			if s.Name == "" || s.Value == 0 {
				continue
			}
			sym := nativeSym{value: s.Value, size: s.Size, name: s.Name, trusted: trusted}
			if prev, ok := seen[s.Value]; !ok ||
				(prefer && !prev.trusted) ||
				(s.Size > 0 && prev.size == 0) ||
				(trusted == prev.trusted && s.Size > prev.size) {
				seen[s.Value] = sym
			}
		}
	}
	if syms, err := f.DynamicSymbols(); err == nil {
		add(syms, nil, false, false)
	}
	if syms, err := f.Symbols(); err == nil {
		add(syms, nil, true, true)
	}
	t := make([]nativeSym, 0, len(seen))
	for _, s := range seen {
		t = append(t, s)
	}
	sort.Slice(t, func(i, j int) bool { return t[i].value < t[j].value })

	segMap := make(map[uint64]uint64)
	pageMask := ^uint64(os.Getpagesize() - 1)
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD || p.Flags&elf.PF_X == 0 {
			continue
		}
		off := p.Off & pageMask
		va := p.Vaddr & pageMask
		if cur, ok := segMap[off]; !ok || va < cur {
			segMap[off] = va
		}
	}
	return &elfInfo{syms: t, segOffToVA: segMap}
}

func (ns *nativeSymbolizer) readMaps(pid int) (string, error) {
	ns.mu.Lock()
	if e, ok := ns.maps[pid]; ok && time.Since(e.at) < 2*time.Second {
		ns.mu.Unlock()
		return e.text, nil
	}
	ns.mu.Unlock()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/maps", pid))
	if err != nil {
		return "", err
	}
	s := string(b)
	ns.mu.Lock()
	ns.maps[pid] = pidMapsEntry{text: s, at: time.Now()}
	ns.mu.Unlock()
	return s, nil
}

// resolveMapFile finds the backing ELF info for a native frame mapping and returns its symbol table.
// m.Start is the ELF virtual address of the mapping, and va is the frame's ELF virtual address.
func (ns *nativeSymbolizer) resolveTable(pid int, m libpf.FrameMappingData, va uint64) (*elfInfo, bool) {
	mapsText, err := ns.readMaps(pid)
	if err != nil {
		return nil, false
	}
	targetStart := uint64(m.Start)
	// Build map of (vmaStart - elfVAOffset) per ELF file to find load bias.
	// Since we know m.FileOffset is the on-disk offset of this segment mapping, and m.Start is its ELF VA,
	// we match /proc/<pid>/maps lines with the same file offset AND whose (vmaStart - m.Start) equals bias
	// AND map_files open succeeds and gives ELF whose segOffToVA[m.FileOffset] == m.Start.
	type candLine struct {
		vStart uint64
		vEnd   uint64
		off    uint64
		path   string
	}
	var cands []candLine
	for _, line := range strings.Split(mapsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		rawPath := fields[5]
		if strings.HasPrefix(rawPath, "[") {
			continue
		}
		wantBase := filepath.Base(strings.TrimSuffix(m.File.Value().FileName.String(), " (deleted)"))
		if wantBase != "" && pathBaseNoSuffix(rawPath) != wantBase {
			continue
		}
		var off uint64
		fmt.Sscanf(fields[2], "%x", &off)
		parts := strings.SplitN(fields[0], "-", 2)
		vStart, _ := strconv.ParseUint(parts[0], 16, 64)
		vEnd, _ := strconv.ParseUint(parts[1], 16, 64)
		cands = append(cands, candLine{vStart: vStart, vEnd: vEnd, off: off, path: rawPath})
	}

	for _, c := range cands {
		if uint64(c.off) != m.FileOffset {
			continue
		}
		// Prefer /proc/<pid>/map_files/<range> so deleted files and container paths work.
		mf := fmt.Sprintf("/proc/%d/map_files/%x-%x", pid, c.vStart, c.vEnd)
		info, err := ns.openELF(mf, mf)
		if err != nil {
			// Try resolving via process root
			rp := fmt.Sprintf("/proc/%d/root%s", pid, strings.TrimSuffix(c.path, " (deleted)"))
			info, err = ns.openELF(rp, rp)
			if err != nil {
				continue
			}
		}
		// Validate this ELF maps our segment offset to m.Start (ELF VA).
		if expectedVA, ok := info.segOffToVA[m.FileOffset]; ok && expectedVA == targetStart {
			return info, true
		}
	}
	// Relaxed fallback: try any candidate with the same file and let symbol lookup by VA decide.
	for _, c := range cands {
		mf := fmt.Sprintf("/proc/%d/map_files/%x-%x", pid, c.vStart, c.vEnd)
		info, err := ns.openELF(mf, mf)
		if err != nil {
			continue
		}
		if _, ok := info.lookupVA(va); ok {
			return info, true
		}
	}
	return nil, false
}

func pathBaseNoSuffix(p string) string {
	return filepath.Base(strings.TrimSuffix(p, " (deleted)"))
}

func (ns *nativeSymbolizer) symbolize(pid int, frame libpf.Frame) (string, bool) {
	if !frame.Mapping.Valid() {
		return "", false
	}
	m := frame.Mapping.Value()
	// Key MUST include FileID: multiple shared libraries have Start==0 and FileOffset==0.
	mapKey := fmt.Sprintf("%d:%x:%x:%x", pid, m.File.Value().FileID.Hash128, uint64(m.Start), m.FileOffset)

	now := time.Now()
	ns.mu.Lock()
	ent, seen := ns.mapCache[mapKey]
	ns.mu.Unlock()
	if seen {
		if ent.info != nil {
			return ent.info.lookupVA(uint64(frame.AddressOrLineno))
		}
		// Negative cache expires after 2 seconds so transiently missing mappings get retried.
		if now.Sub(ent.at) < 2*time.Second {
			return "", false
		}
	}

	t, ok := ns.resolveTable(pid, m, uint64(frame.AddressOrLineno))
	if !ok {
		t = nil
	}
	ns.mu.Lock()
	if len(ns.mapCache) < 8192 {
		ns.mapCache[mapKey] = mapCacheEntry{info: t, at: now}
	}
	ns.mu.Unlock()
	if t == nil {
		return "", false
	}
	return t.lookupVA(uint64(frame.AddressOrLineno))
}
