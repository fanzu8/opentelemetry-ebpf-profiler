package main

import (
	"fmt"
	"strings"
)

// cgroupEntry is one line of /proc/<pid>/cgroup.
//
// cgroup v1:     hierarchy-id:controller-list:path
// cgroup v2:     0::path
// hybrid mode:   both v1 controller lines and the unified "0::path" line.
type cgroupEntry struct {
	Hierarchy   string
	Controllers string
	Path        string
}

func parseProcCgroup(content string) []cgroupEntry {
	var entries []cgroupEntry
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		entries = append(entries, cgroupEntry{
			Hierarchy:   parts[0],
			Controllers: parts[1],
			Path:        parts[2],
		})
	}
	return entries
}

func cgroupEntryMatches(e cgroupEntry, pattern string) bool {
	if pattern == "" {
		return true
	}
	// Match against the cgroup path (most common: container/pod path), the
	// controller-qualified path (e.g. "cpu,cpuacct:/kubepods/...") and the
	// full original line, so v1/v2/hybrid all behave intuitively.
	candidates := []string{
		e.Path,
		e.Controllers + ":" + e.Path,
		e.Hierarchy + ":" + e.Controllers + ":" + e.Path,
	}
	hasGlob := strings.ContainsAny(pattern, "*?[]")
	for _, c := range candidates {
		if strings.Contains(c, pattern) {
			return true
		}
		if hasGlob && wildcardMatch(pattern, c) {
			return true
		}
	}
	return false
}

// wildcardMatch supports shell-style '*'/'?'/'[]' where '*' may cross '/',
// which is convenient for matching cgroup paths like "*/pod-xxx/*".
func wildcardMatch(pattern, s string) bool {
	p, x := 0, 0
	star := -1
	match := 0
	class := func(pat string, ch byte) (bool, int) {
		// simple [] and [!...] support
		i := 1
		neg := false
		if i < len(pat) && (pat[i] == '!' || pat[i] == '^') {
			neg = true
			i++
		}
		matched := false
		for i < len(pat) && pat[i] != ']' {
			if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
				if ch >= pat[i] && ch <= pat[i+2] {
					matched = true
				}
				i += 3
				continue
			}
			if pat[i] == ch {
				matched = true
			}
			i++
		}
		if i >= len(pat) || pat[i] != ']' {
			return false, 0
		}
		if neg {
			matched = !matched
		}
		return matched, i + 1
	}
	for x < len(s) {
		if p < len(pattern) && pattern[p] == '?' {
			p++
			x++
			continue
		}
		if p < len(pattern) && pattern[p] == '[' {
			ok, next := class(pattern[p:], s[x])
			if next > 0 {
				if ok {
					p += next
					x++
					continue
				}
			} else if s[x] == '[' {
				p++
				x++
				continue
			}
		} else if p < len(pattern) && pattern[p] == s[x] && pattern[p] != '*' {
			p++
			x++
			continue
		}
		if p < len(pattern) && pattern[p] == '*' {
			star = p
			match = x
			p++
			continue
		}
		if star != -1 {
			p = star + 1
			match++
			x = match
			continue
		}
		return false
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

func cpuHierarchy(content string) (cgroupEntry, bool) {
	var unified cgroupEntry
	for _, e := range parseProcCgroup(content) {
		if strings.Contains(","+e.Controllers+",", ",cpu,") {
			return e, true
		}
		if e.Hierarchy == "0" && e.Controllers == "" {
			unified = e
		}
	}
	return unified, unified.Hierarchy != ""
}

func cgroupMatches(content, pattern string) bool {
	if pattern == "" {
		return true
	}
	e, ok := cpuHierarchy(content)
	return ok && cgroupEntryMatches(e, pattern)
}

// A literal within a path component must contain its first eight bytes
// somewhere in that component. Don't prefilter controller-qualified matches.
func cpuLiteral(e cgroupEntry, pattern string) ([2]uint64, bool) {
	var result [2]uint64
	if pattern == "" || strings.Contains(e.Hierarchy+":"+e.Controllers+":", pattern) {
		return result, false
	}
	for _, c := range pattern {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c >= '0' && c <= '9' || c == '-' || c == '_') {
			return result, false
		}
	}
	for _, c := range []byte(pattern[:min(8, len(pattern))]) {
		result[0] = result[0]<<8 | uint64(c)
		result[1] = result[1]<<8 | 0xff
	}
	return result, true
}

const minContainerIDPrefixLen = 6

type containerCandidate struct {
	ID      string
	Runtime string
}

var containerScopePrefixes = []struct {
	prefix  string
	runtime string
}{
	{"cri-containerd-", "containerd"},
	{"containerd-", "containerd"},
	{"nerdctl-", "containerd"},
	{"cri-dockerd-", "docker"},
	{"docker-", "docker"},
	{"crio-", "cri-o"},
	{"cri-o-", "cri-o"},
	{"libpod-", "podman"},
	{"podman-", "podman"},
}

func isHexID(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// normalizeContainerID accepts full IDs or short prefixes (common short forms
// are 6/8/12 hex chars) and strips common CRI URL schemes.
func normalizeContainerID(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	for _, scheme := range []string{"docker://", "containerd://", "cri-o://", "crio://", "podman://"} {
		if strings.HasPrefix(s, scheme) {
			s = strings.TrimPrefix(s, scheme)
			break
		}
	}
	if len(s) < minContainerIDPrefixLen {
		return "", fmt.Errorf("invalid container ID %q: need at least %d hex chars", raw, minContainerIDPrefixLen)
	}
	if !isHexID(s) {
		return "", fmt.Errorf("invalid container ID %q: must be hexadecimal", raw)
	}
	return s, nil
}

func parseContainerIDs(values []string) ([]string, error) {
	var out []string
	seen := make(map[string]bool)
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := normalizeContainerID(part)
			if err != nil {
				return nil, err
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func inferContainerRuntime(path string) string {
	lower := strings.ToLower(path)
	switch {
	case strings.Contains(lower, "/docker/") || strings.HasPrefix(lower, "/docker"):
		return "docker"
	case strings.Contains(lower, "/libpod/") || strings.Contains(lower, "libpod-"):
		return "podman"
	case strings.Contains(lower, "/containerd/") || strings.Contains(lower, "containerd-"):
		return "containerd"
	case strings.Contains(lower, "kubepods") || strings.Contains(lower, ".slice"):
		return "kubernetes"
	default:
		return ""
	}
}

func containerCandidatesFromPath(path string) []containerCandidate {
	path = strings.TrimSpace(path)
	if path == "" || path == "/" {
		return nil
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	var out []containerCandidate
	// Walk from leaf to root so nested containers resolve to the innermost one.
	for i := len(segs) - 1; i >= 0; i-- {
		seg := strings.ToLower(segs[i])
		seg = strings.TrimSuffix(seg, ".scope")
		matchedPrefix := false
		for _, p := range containerScopePrefixes {
			if strings.HasPrefix(seg, p.prefix) {
				id := strings.TrimPrefix(seg, p.prefix)
				if len(id) >= minContainerIDPrefixLen && isHexID(id) {
					out = append(out, containerCandidate{ID: id, Runtime: p.runtime})
				}
				matchedPrefix = true
				break
			}
		}
		if matchedPrefix {
			continue
		}
		if len(seg) >= minContainerIDPrefixLen && isHexID(seg) {
			out = append(out, containerCandidate{ID: seg, Runtime: inferContainerRuntime(path)})
		}
	}
	return out
}

// containerCandidatesFromCgroup extracts container ID/runtime candidates from
// /proc/<pid>/cgroup content across cgroup v1/v2 and common CRIs (Docker,
// containerd/CRI, CRI-O, Podman).
func containerCandidatesFromCgroup(content string) []containerCandidate {
	if content == "" {
		return nil
	}
	var out []containerCandidate
	indexByID := make(map[string]int)
	for _, e := range parseProcCgroup(content) {
		for _, c := range containerCandidatesFromPath(e.Path) {
			if idx, ok := indexByID[c.ID]; ok {
				// Hybrid v1/v2 cgroup files may expose the same container ID
				// through a generic raw path first and a runtime-specific
				// systemd scope later (e.g. kubernetes -> containerd). Prefer
				// the more specific runtime while keeping first-seen ID order.
				old := out[idx].Runtime
				if (old == "" || old == "kubernetes") && c.Runtime != "" && c.Runtime != "kubernetes" {
					out[idx].Runtime = c.Runtime
				}
				continue
			}
			indexByID[c.ID] = len(out)
			out = append(out, c)
		}
	}
	return out
}

// extractContainerInfo returns the innermost container ID and inferred runtime.
func extractContainerInfo(content string) (string, string) {
	cands := containerCandidatesFromCgroup(content)
	if len(cands) == 0 {
		return "", ""
	}
	return cands[0].ID, cands[0].Runtime
}

// cgroupMatchesContainerID reports whether the cgroup content contains any
// container ID candidate matching one of the requested full IDs or prefixes.
func cgroupMatchesContainerID(content string, ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	cands := containerCandidatesFromCgroup(content)
	for _, id := range ids {
		for _, c := range cands {
			if strings.HasPrefix(c.ID, id) {
				return true
			}
		}
	}
	return false
}
