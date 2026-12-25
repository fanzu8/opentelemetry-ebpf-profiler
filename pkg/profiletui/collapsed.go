// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ParseCollapsed parses standard folded stack lines ("frame1;frame2 count").
// Lines that are blank or have invalid format return an error.
func ParseCollapsed(path string) (entries map[string]int64, totalLines int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	entries = make(map[string]int64)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		idx := strings.LastIndexByte(line, ' ')
		if idx <= 0 || idx >= len(line)-1 {
			return nil, totalLines, fmt.Errorf("invalid collapsed line %d: %q", totalLines+1, line)
		}
		stackText := strings.TrimSpace(line[:idx])
		count, convErr := strconv.ParseInt(strings.TrimSpace(line[idx+1:]), 10, 64)
		if convErr != nil || count < 0 {
			return nil, totalLines, fmt.Errorf("invalid weight on line %d: %q", totalLines+1, line)
		}
		totalLines++
		if stackText != "" {
			entries[stackText] += count
		}
	}
	if err := sc.Err(); err != nil {
		return nil, totalLines, err
	}
	return entries, totalLines, nil
}

// BuildModelFromCollapsed loads a folded stack file and returns a viewer Model.
// When groupByService is false, the first field of each stack (the service/process
// label added by profile-capture) is kept as the root frame so services can be
// compared; pass groupByService=false to view stacks as they are in the file.
func BuildModelFromCollapsed(ctx context.Context, path string) (*Model, error) {
	return BuildModelFromCollapsedWithScheme(ctx, path, ColorSchemeGrafana)
}

func BuildModelFromCollapsedWithScheme(ctx context.Context, path string, scheme ColorScheme) (*Model, error) {
	entries, lines, err := ParseCollapsed(path)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no stacks found in %s", path)
	}

	tree := NewStackTree(ctx)
	for stackText, weight := range entries {
		frames := strings.Split(stackText, ";")
		cleaned := make([]string, 0, len(frames))
		for _, f := range frames {
			f = strings.TrimSpace(f)
			if f != "" {
				cleaned = append(cleaned, f)
			}
		}
		if len(cleaned) == 0 {
			continue
		}
		if err := tree.Add(cleaned, weight); err != nil {
			return nil, err
		}
	}

	summary := fmt.Sprintf("  file=%s  stacks=%d  lines=%d", filepathBase(path), len(entries), lines)
	m, err := tree.BuildProfileModel("samples", summary)
	if m != nil {
		m.colorScheme = scheme
		m.fileName = filepathBase(path)
	}
	return m, err
}

func filepathBase(path string) string {
	idx := strings.LastIndexByte(path, '/')
	if idx >= 0 {
		return path[idx+1:]
	}
	return path
}
