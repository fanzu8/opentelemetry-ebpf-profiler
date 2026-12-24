// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package tracer

import "strings"

const (
	cgPrefilterFlagCGroup = 1
	cgPrefilterFlagCont   = 2
	cgPrefilterMaxCont    = 2
)

// CGLiteral mirrors struct cg_literal in support/ebpf/cg_prefilter.h.
type CGLiteral struct {
	Value uint64
	Mask  uint64
	Len   uint32
	Pad   uint32
}

// CGPrefilterConfig mirrors struct cg_prefilter_cfg in support/ebpf/cg_prefilter.h.
type CGPrefilterConfig struct {
	Flags uint32
	Pad   uint32
	CG    CGLiteral
	Cont  [cgPrefilterMaxCont]CGLiteral
}

// ExtractCGLiteral extracts the longest literal substring not containing '/'
// or glob metacharacters from pattern. Returns false when no segment of length
// >= 3 is available (in which case kernel prefilter stays disabled for it).
func ExtractCGLiteral(pattern string) (CGLiteral, bool) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return CGLiteral{}, false
	}
	best := ""
	var cur strings.Builder
	flush := func() {
		if cur.Len() > len(best) {
			best = cur.String()
		}
		cur.Reset()
	}
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		if ch == '/' || ch == '*' || ch == '?' || ch == '[' || ch == ']' || ch == '\\' {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	if len(best) < 3 {
		return CGLiteral{}, false
	}
	return packCGLiteral(best[:min(8, len(best))]), true
}

func packCGLiteral(s string) CGLiteral {
	var v, m uint64
	// Little-endian packing: s[0] in bits 7..0 matches C's 64-bit window shifts.
	for i := 0; i < len(s) && i < 8; i++ {
		v |= uint64(s[i]) << (8 * i)
		m |= 0xff << (8 * i)
	}
	return CGLiteral{Value: v, Mask: m, Len: uint32(len(s))}
}

// BuildCGPrefilterConfig builds the kernel map config from raw filter strings.
func BuildCGPrefilterConfig(cgroupPattern string, containerIDs []string) CGPrefilterConfig {
	var cfg CGPrefilterConfig
	if lit, ok := ExtractCGLiteral(cgroupPattern); ok {
		cfg.CG = lit
		cfg.Flags |= cgPrefilterFlagCGroup
	}
	idx := 0
	for _, id := range containerIDs {
		id = strings.TrimSpace(id)
		if len(id) < 6 || idx >= cgPrefilterMaxCont {
			continue
		}
		lit := packCGLiteral(id[:min(8, len(id))])
		cfg.Cont[idx] = lit
		idx++
	}
	// Kernel cont needle matching is OR (any needle may match); enable only when a
	// single container prefix is requested (otherwise leave container filtering
	// entirely to userspace so multi-container OR semantics are never violated).
	if idx == 1 {
		cfg.Flags |= cgPrefilterFlagCont
	} else {
		cfg.Cont = [2]CGLiteral{}
	}
	return cfg
}
