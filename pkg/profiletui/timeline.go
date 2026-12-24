// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// TimelineSample is one CPU sample on the timeline.
type TimelineSample struct {
	Off     int64 // nanoseconds relative to Timeline.T0
	CPU     int32
	StackID uint32
}

// Timeline holds interned stacks and per-sample timestamps/CPU ids.
type Timeline struct {
	T0      int64 // first sample timestamp (Unix nanoseconds)
	T1      int64 // last sample timestamp (Unix nanoseconds)
	Stacks  []string
	Samples []TimelineSample
}

const timelineHeader = "profile-capture-timeline v1"

// WriteTimeline writes the timeline to path atomically via path+".tmp".
func WriteTimeline(path string, tl *Timeline) error {
	if tl == nil {
		return nil
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 64*1024)
	_, _ = fmt.Fprintf(w, "%s %d %d\n", timelineHeader, tl.T0, tl.T1)
	for id, s := range tl.Stacks {
		s = strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
		_, _ = fmt.Fprintf(w, "S %d %s\n", id, s)
	}
	for _, smp := range tl.Samples {
		_, _ = fmt.Fprintf(w, "E %d %d %d\n", smp.Off, smp.CPU, smp.StackID)
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadTimeline reads a timeline file.
func ReadTimeline(path string) (*Timeline, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	tl := &Timeline{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	lineNo := 0
	for sc.Scan() {
		line := sc.Text()
		lineNo++
		if lineNo == 1 {
			parts := strings.Fields(line)
			if len(parts) != 4 || parts[0] != "profile-capture-timeline" || parts[1] != "v1" {
				return nil, fmt.Errorf("invalid timeline header: %q", line)
			}
			v1, e1 := strconv.ParseInt(parts[2], 10, 64)
			v2, e2 := strconv.ParseInt(parts[3], 10, 64)
			if e1 != nil || e2 != nil {
				return nil, fmt.Errorf("invalid timeline range: %q", line)
			}
			tl.T0, tl.T1 = v1, v2
			continue
		}
		if len(line) < 3 {
			continue
		}
		switch line[0] {
		case 'S':
			rest := line[2:]
			sp := strings.IndexByte(rest, ' ')
			if sp <= 0 {
				return nil, fmt.Errorf("invalid stack line %d", lineNo)
			}
			id, err := strconv.ParseUint(rest[:sp], 10, 32)
			if err != nil {
				return nil, fmt.Errorf("invalid stack id on line %d: %v", lineNo, err)
			}
			for uint64(len(tl.Stacks)) <= id {
				tl.Stacks = append(tl.Stacks, "")
			}
			tl.Stacks[id] = rest[sp+1:]
		case 'E':
			parts := strings.Fields(line[2:])
			if len(parts) != 3 {
				return nil, fmt.Errorf("invalid event line %d", lineNo)
			}
			off, e1 := strconv.ParseInt(parts[0], 10, 64)
			cpu, e2 := strconv.ParseInt(parts[1], 10, 32)
			sid, e3 := strconv.ParseUint(parts[2], 10, 32)
			if e1 != nil || e2 != nil || e3 != nil {
				return nil, fmt.Errorf("invalid event values on line %d", lineNo)
			}
			tl.Samples = append(tl.Samples, TimelineSample{Off: off, CPU: int32(cpu), StackID: uint32(sid)})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return tl, nil
}

// span returns the timeline duration in nanoseconds (at least 1).
func (tl *Timeline) span() int64 {
	d := tl.T1 - tl.T0
	if d <= 0 {
		return 1
	}
	return d
}

// bucketOf maps a sample offset (relative to T0) to [0, nb).
func (tl *Timeline) bucketOf(off int64, nb int) int {
	if nb <= 1 || tl.T1 <= tl.T0 {
		return 0
	}
	if off < 0 {
		off = 0
	}
	span := tl.span()
	b := int(int64(nb) * off / span)
	if b >= nb {
		b = nb - 1
	}
	if b < 0 {
		b = 0
	}
	return b
}

// BucketTotals returns the sample count in each of nb time buckets.
func (tl *Timeline) BucketTotals(nb int) []int64 {
	if nb <= 0 {
		nb = 1
	}
	out := make([]int64, nb)
	for _, s := range tl.Samples {
		out[tl.bucketOf(s.Off, nb)]++
	}
	return out
}

// WindowEntries aggregates folded stacks (label;frame;... form, as stored in tl.Stacks)
// for samples in buckets [lo, hi] (inclusive). If cpus is non-nil and non-empty,
// only samples on those CPUs are included.
func (tl *Timeline) WindowEntries(lo, hi int, nb int, cpus map[int]bool) map[string]int64 {
	out := make(map[string]int64)
	if lo < 0 {
		lo = 0
	}
	if hi >= nb {
		hi = nb - 1
	}
	if lo > hi {
		return out
	}
	for _, s := range tl.Samples {
		if cpus != nil && len(cpus) > 0 && !cpus[int(s.CPU)] {
			continue
		}
		b := tl.bucketOf(s.Off, nb)
		if b < lo || b > hi {
			continue
		}
		if int(s.StackID) >= len(tl.Stacks) {
			continue
		}
		st := tl.Stacks[s.StackID]
		if st != "" {
			out[st]++
		}
	}
	return out
}

// CPUs returns the sorted list of distinct CPU IDs seen in the timeline.
func (tl *Timeline) CPUs() []int {
	seen := make(map[int]bool)
	for _, s := range tl.Samples {
		seen[int(s.CPU)] = true
	}
	out := make([]int, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
