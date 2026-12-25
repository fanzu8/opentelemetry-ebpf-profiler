package tui

import (
	"fmt"
	"math"
	"strings"
)

// ColorScheme selects how flamegraph bars are colored.
type ColorScheme string

const (
	// ColorSchemeFire is the classic warm orange/red flame color palette.
	ColorSchemeFire ColorScheme = "fire"
	// ColorSchemeGrafana uses Grafana's package-based pastel palette (default).
	ColorSchemeGrafana ColorScheme = "grafana"
	// The following are ported from Brendan Gregg's flamegraph.pl standard palettes.
	ColorSchemeNeon   ColorScheme = "neon"
	ColorSchemePastel ColorScheme = "pastel"
	ColorSchemeMem    ColorScheme = "mem"
	ColorSchemeJava   ColorScheme = "java"
	ColorSchemeRed    ColorScheme = "red"
	ColorSchemeGreen  ColorScheme = "green"
	ColorSchemeBlue   ColorScheme = "blue"
	ColorSchemeAqua   ColorScheme = "aqua"
	ColorSchemeYellow ColorScheme = "yellow"
	ColorSchemePurple ColorScheme = "purple"
	ColorSchemeOrange ColorScheme = "orange"
	ColorSchemePink   ColorScheme = "pink"
)

// ParseColorScheme parses a color scheme name or shorthand. Empty falls back to grafana (default);
// unknown values also fall back to grafana for internal use. CLI callers should use
// ParseColorSchemeStrict to reject typos.
func ParseColorScheme(s string) ColorScheme {
	cs, _ := ParseColorSchemeStrict(s)
	return cs
}

// ParseColorSchemeStrict accepts full names and shorthands. Empty defaults to grafana.
// Returns an error for any unrecognized value.
func ParseColorSchemeStrict(s string) (ColorScheme, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "fire", "f", "flame", "flames", "hot":
		return ColorSchemeFire, nil
	case "grafana", "g", "graf", "package", "packagebased", "":
		return ColorSchemeGrafana, nil
	case "neon":
		return ColorSchemeNeon, nil
	case "pastel":
		return ColorSchemePastel, nil
	case "mem":
		return ColorSchemeMem, nil
	case "java":
		return ColorSchemeJava, nil
	case "red":
		return ColorSchemeRed, nil
	case "green":
		return ColorSchemeGreen, nil
	case "blue":
		return ColorSchemeBlue, nil
	case "aqua":
		return ColorSchemeAqua, nil
	case "yellow":
		return ColorSchemeYellow, nil
	case "purple":
		return ColorSchemePurple, nil
	case "orange":
		return ColorSchemeOrange, nil
	case "pink":
		return ColorSchemePink, nil
	default:
		return "", fmt.Errorf("invalid color scheme %q: valid values are grafana (g, default), fire (f), neon, pastel, mem, java, red, green, blue, aqua, yellow, purple, orange, pink", s)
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
	switch scheme {
	case ColorSchemeFire:
		h := murmur3_32(label, 17)
		return firePalette[int(h)%len(firePalette)]
	case ColorSchemeGrafana:
		return grafanaBarColor(label)
	default:
		if !isExtendedScheme(scheme) {
			return grafanaBarColor(label)
		}
		return extendedBarColor(scheme, label)
	}
}

func isExtendedScheme(s ColorScheme) bool {
	switch s {
	case ColorSchemeNeon, ColorSchemePastel, ColorSchemeMem, ColorSchemeJava,
		ColorSchemeRed, ColorSchemeGreen, ColorSchemeBlue, ColorSchemeAqua,
		ColorSchemeYellow, ColorSchemePurple, ColorSchemeOrange, ColorSchemePink:
		return true
	}
	return false
}

// extendedBarColor implements flamegraph.pl-style palettes: namehash -> deterministic
// variation (hue/sat/light offsets + rgb-vs-bgr shuffle) around a per-scheme base range.
func extendedBarColor(scheme ColorScheme, label string) string {
	hash := murmur3_32(label, 0x10000)
	namehash := hash & 0xffffffff

	switch scheme {
	case ColorSchemeRed:
		return flameColor(float64(0+namehash%10), float64(80+namehash%20), float64(55+namehash%20), namehash, scheme)
	case ColorSchemeGreen:
		return flameColor(float64(115+namehash%20), float64(80+namehash%20), float64(55+namehash%20), namehash, scheme)
	case ColorSchemeBlue:
		return flameColor(float64(225+namehash%30), float64(70+namehash%30), float64(50+namehash%25), namehash, scheme)
	case ColorSchemeAqua:
		return flameColor(float64(185+namehash%20), float64(60+namehash%30), float64(50+namehash%30), namehash, scheme)
	case ColorSchemeYellow:
		return flameColor(float64(45+namehash%20), float64(80+namehash%20), float64(60+namehash%20), namehash, scheme)
	case ColorSchemePurple:
		return flameColor(float64(270+namehash%25), float64(60+namehash%30), float64(55+namehash%20), namehash, scheme)
	case ColorSchemeOrange:
		return flameColor(float64(20+namehash%20), float64(85+namehash%15), float64(55+namehash%20), namehash, scheme)
	case ColorSchemePink:
		return flameColor(float64(295+namehash%25), float64(65+namehash%25), float64(60+namehash%20), namehash, scheme)
	case ColorSchemeNeon:
		// High-saturation vivid palette (flamegraph.pl "neon" uses fire-ish hue + high sat).
		u := namehash % 100
		h := 10 + float64(u)*0.2 + float64(namehash%10)
		return flameColor(h, 100, 40+float64(namehash%40), namehash, scheme)
	case ColorSchemePastel:
		u := namehash % 100
		h := 5 + float64(u)*2.7
		return flameColor(h, 40+float64(namehash%25), 70+float64(namehash%20), namehash, scheme)
	case ColorSchemeMem:
		return memBarColor(label, namehash)
	case ColorSchemeJava:
		return javaBarColor(label, namehash)
	}
	return grafanaBarColor(label)
}

// flameColor varies HSL and optionally shuffles RGB channels just like flamegraph.pl
// so two adjacent frames with different hashes stay visually distinguishable.
func flameColor(h, s, l float64, namehash uint32, _ ColorScheme) string {
	// Small deterministic variation.
	h = math.Mod(h, 360)
	s = clampFloat(s, 30, 100)
	l = clampFloat(l, 35, 88)
	if namehash&1 == 1 {
		return hslToRGBBGRHex(h, s, l)
	}
	return hslToRGBHex(h, s, l)
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// hslToRGBBGRHex converts HSL to hex with R and B channels swapped (flamegraph.pl "rgb()" shuffle).
func hslToRGBBGRHex(h, s, l float64) string {
	hex := hslToRGBHex(h, s, l)
	// hex format: #rrggbb -> swap r and b => #bbggrr
	if len(hex) == 7 {
		return "#" + hex[5:7] + hex[3:5] + hex[1:3]
	}
	return hex
}

// memBarColor ports flamegraph.pl's "mem" palette: all about memory allocation functions.
func memBarColor(label string, namehash uint32) string {
	l := strings.ToLower(label)
	b := "warm"
	switch {
	case strings.Contains(l, "::") && strings.Contains(l, "alloc"):
		b = "green"
	case strings.Contains(l, "malloc"), strings.Contains(l, "free"):
		b = "green"
	case strings.Contains(l, "realloc"), strings.Contains(l, "calloc"):
		b = "green"
	case strings.Contains(l, "mmap"), strings.Contains(l, "munmap"):
		b = "aqua"
	case strings.Contains(l, "page_fault"), strings.Contains(l, "pagefault"):
		b = "yellow"
	case strings.Contains(l, "brk"), strings.Contains(l, "sbrk"):
		b = "warm"
	case strings.Contains(l, "memcpy"), strings.Contains(l, "memset"), strings.Contains(l, "memmove"):
		b = "blue"
	case strings.Contains(l, "copy"), strings.Contains(l, "clear"):
		b = "blue"
	}
	v := namehash % 4
	hue := 0.0
	sat := 80.0
	lig := 55.0
	switch b {
	case "green":
		hue = 120 + float64(v*5)
		sat = 70 + float64(v*5)
	case "aqua":
		hue = 190 + float64(v*4)
		sat = 65 + float64(v*5)
	case "yellow":
		hue = 50 + float64(v*4)
		sat = 80 + float64(v*4)
	case "blue":
		hue = 220 + float64(v*6)
		sat = 65 + float64(v*6)
	default: // warm
		hue = 15 + float64(v*8)
		sat = 75 + float64(v*5)
		lig = 55 + float64(v*4)
	}
	if namehash&1 == 1 {
		return hslToRGBBGRHex(hue, sat, lig)
	}
	return hslToRGBHex(hue, sat, lig)
}

// javaBarColor ports flamegraph.pl's "java" palette: color Java frames by package prefix.
// Java core packages get distinct base hues (java.*/javax.* green, sun.* yellow-orange,
// jdk.* blue, framework/pkg prefixes purple/pink/teal/orange), similar to how
// flamegraph.pl's java.pl groups Java stacks by package.
func javaBarColor(label string, namehash uint32) string {
	l := label
	var hue, sat, lig float64
	switch {
	case strings.HasPrefix(l, "java.lang."), strings.HasPrefix(l, "java.lang/"):
		hue = 122
		sat = 72
		lig = 58
	case strings.HasPrefix(l, "java."), strings.HasPrefix(l, "java/"), strings.HasPrefix(l, "javax."):
		hue = 140
		sat = 65
		lig = 62
	case strings.HasPrefix(l, "sun."), strings.HasPrefix(l, "com.sun."):
		hue = 32
		sat = 78
		lig = 60
	case strings.HasPrefix(l, "jdk."), strings.HasPrefix(l, "java.util.concurrent"):
		hue = 205
		sat = 70
		lig = 60
	case strings.HasPrefix(l, "org."):
		hue = 270
		sat = 58
		lig = 62
	case strings.HasPrefix(l, "com."):
		hue = 305
		sat = 60
		lig = 65
	case strings.HasPrefix(l, "io."), strings.HasPrefix(l, "net."):
		hue = 185
		sat = 62
		lig = 58
	case strings.HasPrefix(l, "kotlin."), strings.HasPrefix(l, "scala."):
		hue = 250
		sat = 65
		lig = 62
	default:
		// Other classes: rotate within a small set of distinct hues by leading name hash.
		baseHues := []float64{12, 48, 90, 160, 215, 285, 330}
		hue = baseHues[int(namehash)%len(baseHues)]
		sat = 58
		lig = 60
	}
	// Small per-frame variation so adjacent methods aren't identical.
	hue += float64(namehash%12) - 6
	sat += float64(namehash%10) - 5
	lig += float64((namehash>>4)%12) - 6
	hue = math.Mod(hue+360, 360)
	if namehash&1 == 1 {
		return hslToRGBBGRHex(hue, sat, lig)
	}
	return hslToRGBHex(hue, sat, lig)
}
