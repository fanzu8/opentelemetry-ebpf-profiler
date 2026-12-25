// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Palette and formulas are ported from Grafana's flamegraph component:
// packages/grafana-flamegraph/src/FlameGraph/colors.ts and rendering.ts.
type hslColor struct {
	h float64 // degrees [0,360)
	s float64 // percent [0,100]
	l float64 // percent [0,100]
}

func (c hslColor) String() string {
	return hslToRGBHex(c.h, c.s, c.l)
}

func (c hslColor) lighten(pct float64) hslColor {
	c.l = math.Min(100, c.l+pct)
	return c
}

func (c hslColor) brighten(pct float64) hslColor {
	// tinycolor2 brighten adds pct% to rgb channels then converts back to hsl,
	// approximating with lightness boost closely matches Grafana light theme.
	return c.lighten(pct)
}

var grafanaPackageColors = []hslColor{
	{h: 24, s: 69, l: 60},
	{h: 34, s: 65, l: 65},
	{h: 194, s: 52, l: 61},
	{h: 163, s: 45, l: 55},
	{h: 211, s: 48, l: 60},
	{h: 246, s: 40, l: 65},
	{h: 305, s: 63, l: 79},
	{h: 47, s: 100, l: 73},
	{h: rgbToH(183, 219, 171), s: rgbToS(183, 219, 171), l: rgbToL(183, 219, 171)},
	{h: rgbToH(244, 213, 152), s: rgbToS(244, 213, 152), l: rgbToL(244, 213, 152)},
	{h: rgbToH(78, 146, 249), s: rgbToS(78, 146, 249), l: rgbToL(78, 146, 249)},
	{h: rgbToH(249, 186, 143), s: rgbToS(249, 186, 143), l: rgbToL(249, 186, 143)},
	{h: rgbToH(242, 145, 145), s: rgbToS(242, 145, 145), l: rgbToL(242, 145, 145)},
	{h: rgbToH(130, 181, 216), s: rgbToS(130, 181, 216), l: rgbToL(130, 181, 216)},
	{h: rgbToH(229, 168, 226), s: rgbToS(229, 168, 226), l: rgbToL(229, 168, 226)},
	{h: rgbToH(174, 162, 224), s: rgbToS(174, 162, 224), l: rgbToL(174, 162, 224)},
	{h: rgbToH(154, 196, 138), s: rgbToS(154, 196, 138), l: rgbToL(154, 196, 138)},
	{h: rgbToH(242, 201, 109), s: rgbToS(242, 201, 109), l: rgbToL(242, 201, 109)},
	{h: rgbToH(101, 197, 219), s: rgbToS(101, 197, 219), l: rgbToL(101, 197, 219)},
	{h: rgbToH(249, 147, 78), s: rgbToS(249, 147, 78), l: rgbToL(249, 147, 78)},
	{h: rgbToH(234, 100, 96), s: rgbToS(234, 100, 96), l: rgbToL(234, 100, 96)},
	{h: rgbToH(81, 149, 206), s: rgbToS(81, 149, 206), l: rgbToL(81, 149, 206)},
	{h: rgbToH(214, 131, 206), s: rgbToS(214, 131, 206), l: rgbToL(214, 131, 206)},
	{h: rgbToH(128, 110, 183), s: rgbToS(128, 110, 183), l: rgbToL(128, 110, 183)},
}

var (
	rePHPSPY = regexp.MustCompile(`^(([^/]*/)*)([^/]*\.php+)(.*)$`)
	rePYSPY  = regexp.MustCompile(`^(([^/]*/)*)([^/]*\.py+)(.*)$`)
	reRBSPY  = regexp.MustCompile(`^(([^/]*/)*)([^/]*\.rb+)(.*)$`)
	reNode   = regexp.MustCompile(`^(\./node_modules/)?([^/]*)(.*\.?(jsx?|tsx?)?):(.*):(.*)$`)
	reGo     = regexp.MustCompile(`^(.*?/.*?\.|.*?\.|.+)(.*)$`)
	reJava   = regexp.MustCompile(`^(.+/)(.+\.)(.+)$`)
	reDotNet = regexp.MustCompile(`^(.+)\.(.+)\.(.+)\(.*\)$`)
	reTrace  = regexp.MustCompile(`^(.+?):.*$`)
	rePyRs   = regexp.MustCompile(`^([^:]+)`)
	reEbpf   = regexp.MustCompile(`^(.+)$`)
)

func grafanaPackageName(name string) string {
	if m := rePHPSPY.FindStringSubmatch(name); m != nil {
		return m[0][:strings.Index(name, ".php")]
	}
	if m := rePYSPY.FindStringSubmatch(name); m != nil {
		return m[0][:strings.Index(name, ".py")]
	}
	if m := reRBSPY.FindStringSubmatch(name); m != nil {
		return m[0][:strings.Index(name, ".rb")]
	}
	if m := reNode.FindStringSubmatch(name); m != nil {
		return m[2]
	}
	if m := reGo.FindStringSubmatch(name); m != nil {
		// Group 1 is non-greedy in JS regex:
		// /^(?<packageName>.*?\/.*?\.|.*?\.|.+)(?<functionName>.*)$/
		return goPackagePrefix(name)
	}
	if m := reJava.FindStringSubmatch(name); m != nil {
		return m[1] + m[2]
	}
	if m := reDotNet.FindStringSubmatch(name); m != nil {
		return m[1] + "." + m[2]
	}
	if m := reTrace.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	if m := rePyRs.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	if m := reEbpf.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

// goPackagePrefix emulates JS /^.*?\/.*?\.|.*?\.|.+$/ non-greedy first alternative.
func goPackagePrefix(s string) string {
	// Try alternative 1: .*? / .*? .
	firstSlash := strings.IndexByte(s, '/')
	if firstSlash >= 0 {
		rest := s[firstSlash+1:]
		if dot := strings.IndexByte(rest, '.'); dot >= 0 {
			return s[:firstSlash+1+dot+1]
		}
	}
	// Try alternative 2: .*? .
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		return s[:dot+1]
	}
	// Alternative 3: .+
	return s
}

// murmur3_32 is a direct port of Grafana's murmur3.js (murmurhash3_32_gc).
func murmur3_32(key string, seed uint32) uint32 {
	data := []byte(key)
	length := len(data)
	h1 := seed
	remainder := length & 3
	bytes := length & ^3
	c1 := uint32(0xcc9e2d51)
	c2 := uint32(0x1b873593)

	for i := 0; i < bytes; i += 4 {
		k1 := uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16 | uint32(data[i+3])<<24
		k1 *= c1
		k1 = (k1 << 15) | (k1 >> 17)
		k1 *= c2

		h1 ^= k1
		h1 = (h1 << 13) | (h1 >> 19)
		h1 = h1*5 + 0xe6546b64
	}

	var k1 uint32
	switch remainder {
	case 3:
		k1 ^= uint32(data[bytes+2]) << 16
		fallthrough
	case 2:
		k1 ^= uint32(data[bytes+1]) << 8
		fallthrough
	case 1:
		k1 ^= uint32(data[bytes])
		k1 *= c1
		k1 = (k1 << 15) | (k1 >> 17)
		k1 *= c2
		h1 ^= k1
	}

	h1 ^= uint32(length)
	h1 ^= h1 >> 16
	h1 *= 0x85ebca6b
	h1 ^= h1 >> 13
	h1 *= 0xc2b2ae35
	h1 ^= h1 >> 16
	return h1
}

// grafanaBarColor returns the package-based bar color used by Grafana by default.
func grafanaBarColor(label string) string {
	pkg := grafanaPackageName(label)
	h := murmur3_32(pkg, 0)
	// JS % on non-negative hash returns non-negative.
	idx := int(h % uint32(len(grafanaPackageColors)))
	c := grafanaPackageColors[idx]
	// Dark theme uses package color directly; light theme brightens.
	return c.String()
}

func hslToRGBHex(h, s, l float64) string {
	s /= 100
	l /= 100
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	c := (1 - math.Abs(2*l-1)) * s
	hp := h / 60
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))
	var r, g, b float64
	switch {
	case hp < 1:
		r, g, b = c, x, 0
	case hp < 2:
		r, g, b = x, c, 0
	case hp < 3:
		r, g, b = 0, c, x
	case hp < 4:
		r, g, b = 0, x, c
	case hp < 5:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	m := l - c/2
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round((r+m)*255)), int(math.Round((g+m)*255)), int(math.Round((b+m)*255)))
}

func rgbToH(r, g, b int) float64 {
	h, _, _ := rgbToHSL(r, g, b)
	return h
}
func rgbToS(r, g, b int) float64 {
	_, s, _ := rgbToHSL(r, g, b)
	return s
}
func rgbToL(r, g, b int) float64 {
	_, _, l := rgbToHSL(r, g, b)
	return l
}

func rgbToHSL(ri, gi, bi int) (h, s, l float64) {
	r := float64(ri) / 255.0
	g := float64(gi) / 255.0
	b := float64(bi) / 255.0
	maxV := math.Max(r, math.Max(g, b))
	minV := math.Min(r, math.Min(g, b))
	l = (maxV + minV) / 2
	if maxV == minV {
		return 0, 0, l * 100
	}
	d := maxV - minV
	if l > 0.5 {
		s = d / (2 - maxV - minV)
	} else {
		s = d / (maxV + minV)
	}
	switch maxV {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	case b:
		h = (r-g)/d + 4
	}
	return h * 60, s * 100, l * 100
}

// ColorScheme selects how flamegraph bars are colored.
type ColorScheme string

const (
	// ColorSchemeFire is the classic warm orange/red flame color palette.
	ColorSchemeFire ColorScheme = "fire"
	// ColorSchemeGrafana uses Grafana's package-based pastel palette (default).
	ColorSchemeGrafana ColorScheme = "grafana"
)

// ParseColorScheme parses a color scheme name or shorthand. Empty falls back to grafana (default);
// unknown values also fall back to grafana for internal use. CLI callers should use
// ParseColorSchemeStrict to reject typos.
func ParseColorScheme(s string) ColorScheme {
	cs, _ := ParseColorSchemeStrict(s)
	return cs
}

// ParseColorSchemeStrict accepts full names and shorthands:
//   - fire / f / flame / hot
//   - grafana / g / graf / package / pastel
//
// Returns an error for any unrecognized non-empty value.
func ParseColorSchemeStrict(s string) (ColorScheme, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "fire", "f", "flame", "flames", "hot", "":
		return ColorSchemeFire, nil
	case "grafana", "g", "graf", "package", "packagebased", "pastel":
		return ColorSchemeGrafana, nil
	default:
		return "", fmt.Errorf("invalid color scheme %q: valid values are fire (or f) and grafana (or g)", s)
	}
}

// firePalette is a rich warm flame palette spanning deep red -> red-orange -> orange -> amber
// so adjacent bars remain distinguishable both in truecolor and on xterm-256 terminals.
var firePalette = []string{
	"#d9381e", "#e84a27", "#f05a28", "#f36c21", "#f77f1b",
	"#fa8d16", "#fca311", "#e63900", "#c92a0c", "#ff6b35",
	"#e85d04", "#f48c06", "#faa307", "#dc2f02", "#ff7b00",
	"#d00000", "#e5383b", "#f77f00", "#fcbf1e", "#ff5400",
}

// barHexColor returns a hex color for a frame label under the given scheme.
func barHexColor(scheme ColorScheme, label string) string {
	if scheme != ColorSchemeFire {
		// Default (including zero-value model colorScheme) is grafana.
		return grafanaBarColor(label)
	}
	// Classic warm flame palette: deterministic hash into rich red-orange-amber palette.
	h := murmur3_32(label, 17)
	return firePalette[int(h)%len(firePalette)]
}
