// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

// profile-capture runs the eBPF profiler in-process for a fixed duration and
// writes folded stacks (and optionally raw JSON events) directly to files.
// It is intended for short ad-hoc captures on a single machine.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/ebpf-profiler/collector/config"
	"go.opentelemetry.io/ebpf-profiler/internal/controller"
	"go.opentelemetry.io/ebpf-profiler/internal/linux"
	intlog "go.opentelemetry.io/ebpf-profiler/internal/log"
	"go.opentelemetry.io/ebpf-profiler/libpf"
	"go.opentelemetry.io/ebpf-profiler/metrics"
	profiletui "go.opentelemetry.io/ebpf-profiler/pkg/profiletui"
	"go.opentelemetry.io/ebpf-profiler/reporter/samples"
	"go.opentelemetry.io/ebpf-profiler/tracer"
	"go.opentelemetry.io/otel/metric/noop"
)

type tuiTimelineSample = profiletui.TimelineSample

type rawEvent struct {
	Timestamp   uint64   `json:"timestamp_unix_nano"`
	PID         int      `json:"pid"`
	TID         int      `json:"tid"`
	Comm        string   `json:"comm"`
	Process     string   `json:"process"`
	Executable  string   `json:"executable"`
	Service     string   `json:"service,omitempty"`
	ContainerID string   `json:"container_id,omitempty"`
	Frames      []string `json:"frames"`
	FrameAddrs  []string `json:"frame_addrs,omitempty"`
	Origin      int      `json:"origin"`
}

type durationValue struct {
	target *time.Duration
}

func (d durationValue) String() string {
	return d.target.String()
}

func (d durationValue) Set(s string) error {
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		*d.target = time.Duration(v * float64(time.Second))
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q (use e.g. 30s, 3m, or bare seconds like 180)", s)
	}
	*d.target = v
	return nil
}

type cgroupCacheEntry struct {
	content string
	at      time.Time
}

type captureReporter struct {
	mu           sync.Mutex
	writeMu      sync.Mutex
	pidSet       map[int]bool
	comms        []string
	cgroup       string
	containerIDs []string
	process      string
	output       string
	rawPath      string
	rawFile      *os.File
	sym          *nativeSymbolizer
	counts       map[string]int64
	total        int64
	tlStacks     []string
	tlStackIDs   map[string]uint32
	tlSamples    []tuiTimelineSample
	tlFirst      bool
	tlMinTS      uint64
	tlMaxTS      uint64
	lastWrite    time.Time
	cacheMu      sync.Mutex
	cgroupCache  map[int]cgroupCacheEntry
	writeErrs    []error
	selfPID      int  // current process PID; excluded by default to avoid profiling ourselves
	keepSelf     bool // true if user explicitly targeted our own PID via --pid
}

func newCaptureReporter(pidSet map[int]bool, comms []string, cgroup string, containerIDs []string, process, output, rawPath string, includeSelf ...bool) (*captureReporter, error) {
	r := &captureReporter{
		pidSet:       pidSet,
		comms:        comms,
		cgroup:       cgroup,
		containerIDs: containerIDs,
		process:      strings.ToLower(process),
		output:       output,
		rawPath:      rawPath,
		counts:       make(map[string]int64),
		cgroupCache:  make(map[int]cgroupCacheEntry),
		sym:          newNativeSymbolizer(),
		tlStackIDs:   make(map[string]uint32),
		tlFirst:      true,
		selfPID:      os.Getpid(),
		keepSelf:     pidSet[os.Getpid()] || (len(includeSelf) > 0 && includeSelf[0]),
	}
	// Fail fast on unwritable output locations BEFORE loading eBPF and waiting.
	// Probe via a temporary file so an existing --output file is never truncated
	// before capture actually runs.
	if output != "" {
		if fi, err := os.Stat(output); err == nil && fi.IsDir() {
			r.sym.close()
			return nil, fmt.Errorf("invalid --output %q: is a directory, expected a file path", output)
		}
		probe := output + ".probe.tmp"
		f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			r.sym.close()
			return nil, fmt.Errorf("cannot write --output directory (checked %q): %w", filepath.Dir(output), err)
		}
		_ = f.Close()
		_ = os.Remove(probe)
	}
	if rawPath != "" {
		f, err := os.OpenFile(rawPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			r.sym.close()
			return nil, fmt.Errorf("cannot open --jsonl %q for writing: %w", rawPath, err)
		}
		r.rawFile = f
	}
	return r, nil
}

func (r *captureReporter) Start(ctx context.Context) error {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.Flush()
			}
		}
	}()
	return nil
}

func (r *captureReporter) Stop() {
	_ = r.Close()
}

func (r *captureReporter) Close() error {
	r.Flush()
	r.sym.close()
	var rawErr error
	if r.rawFile != nil {
		rawErr = r.rawFile.Sync()
		if err := r.rawFile.Close(); rawErr == nil {
			rawErr = err
		}
		r.rawFile = nil
	}

	r.mu.Lock()
	errList := append([]error(nil), r.writeErrs...)
	r.mu.Unlock()
	if rawErr != nil {
		errList = append(errList, fmt.Errorf("jsonl write/sync: %w", rawErr))
	}
	if len(errList) > 0 {
		return errList[0]
	}
	return nil
}

func sanitize(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ";", "_")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if s == "" {
		return "<unknown>"
	}
	return s
}

func envService(meta *samples.TraceEventMeta) string {
	for k, v := range meta.EnvVars {
		if k.String() == "OTEL_SERVICE_NAME" {
			return v.String()
		}
	}
	return ""
}

func (r *captureReporter) readCgroup(pid int) (string, error) {
	r.cacheMu.Lock()
	if e, ok := r.cgroupCache[pid]; ok && time.Since(e.at) < 2*time.Second {
		r.cacheMu.Unlock()
		return e.content, nil
	}
	r.cacheMu.Unlock()

	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return "", err
	}
	content := strings.TrimSpace(string(b))

	r.cacheMu.Lock()
	r.cgroupCache[pid] = cgroupCacheEntry{content: content, at: time.Now()}
	r.cacheMu.Unlock()
	return content, nil
}

func (r *captureReporter) match(meta *samples.TraceEventMeta) bool {
	// Never let the profiler's own runtime/GC/collector overhead pollute the
	// captured profile unless the user explicitly asked for our PID.
	if r.selfPID != 0 && int(meta.PID) == r.selfPID && !r.keepSelf {
		return false
	}
	exe := meta.ExecutablePath.String()
	if r.process != "" && exe == "" {
		if link, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", int(meta.PID))); err == nil {
			exe = link
		}
	}
	return matchPIDInfo(
		int(meta.PID), int(meta.TID), r.pidSet, r.comms, r.cgroup, r.containerIDs, r.process,
		meta.Comm.String(), meta.ProcessName.String(), filepath.Base(exe), r.readCgroup,
	)
}

func matchPIDInfo(pid, tid int, pidSet map[int]bool, comms []string, cgroup string, containerIDs []string, process, comm, procName, exeBase string, readCgroup func(int) (string, error)) bool {
	if len(pidSet) > 0 && !pidSet[pid] && !pidSet[tid] {
		return false
	}
	if !matchComm(comms, comm) {
		return false
	}
	if cgroup != "" || len(containerIDs) > 0 {
		content, err := readCgroup(pid)
		if err != nil {
			return false
		}
		if cgroup != "" && !cgroupMatches(content, cgroup) {
			return false
		}
		if len(containerIDs) > 0 && !cgroupMatchesContainerID(content, containerIDs) {
			return false
		}
	}
	if process != "" {
		p := strings.ToLower(process)
		names := []string{procName, comm, exeBase}
		found := false
		for _, n := range names {
			if strings.Contains(strings.ToLower(strings.TrimSpace(n)), p) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (r *captureReporter) frames(pid int, trace *libpf.Trace) []string {
	frames := make([]string, 0, len(trace.Frames))
	// The eBPF unwinder reports frames leaf-to-root; reverse them so the
	// folded output is root-to-leaf as expected by flamegraph tools.
	for i := len(trace.Frames) - 1; i >= 0; i-- {
		frame := trace.Frames[i].Value()
		name := frame.FunctionName.String()
		if name == "" && !frame.Type.IsError() {
			if resolved, ok := r.sym.symbolize(pid, frame); ok {
				name = resolved
			}
		}
		if name == "" {
			if frame.Mapping.Valid() {
				mf := frame.Mapping.Value().File.Value().FileName.String()
				if mf != "" {
					name = fmt.Sprintf("%s+0x%x", filepath.Base(strings.TrimSuffix(mf, " (deleted)")), uint64(frame.AddressOrLineno))
				}
			}
			if name == "" {
				name = fmt.Sprintf("0x%x", uint64(frame.AddressOrLineno))
			}
		}
		frames = append(frames, sanitize(name))
	}
	return frames
}

func (r *captureReporter) ReportTraceEvent(trace *libpf.Trace, meta *samples.TraceEventMeta) error {
	if !r.match(meta) {
		return nil
	}
	frames := r.frames(int(meta.PID), trace)
	if len(frames) == 0 {
		return nil
	}
	label := envService(meta)
	if label == "" {
		label = strings.TrimSpace(meta.ProcessName.String())
	}
	if label == "" {
		label = strings.TrimSpace(meta.Comm.String())
	}
	// Linux comm is limited to 15 bytes: use the full executable filename only when
	// comm is empty or likely truncated (len == 15), so python3/java/php stay unchanged.
	if label == "" || len(label) >= 15 {
		if exe := strings.TrimSuffix(meta.ExecutablePath.String(), " (deleted)"); exe != "" {
			label = filepath.Base(exe)
		}
	}
	if label == "" {
		label = fmt.Sprintf("pid-%d", meta.PID)
	}
	key := sanitize(label) + ";" + strings.Join(frames, ";")

	r.mu.Lock()
	r.counts[key]++
	r.total++
	r.recordTimelineSample(key, uint64(meta.Timestamp), meta.CPU)
	if r.rawFile != nil {
		var fAddrs []string
		for j := len(trace.Frames) - 1; j >= 0; j-- {
			fAddrs = append(fAddrs, "0x"+strconv.FormatUint(uint64(trace.Frames[j].Value().AddressOrLineno), 16))
		}
		ev := rawEvent{
			Timestamp:   uint64(meta.Timestamp),
			PID:         int(meta.PID),
			TID:         int(meta.TID),
			Comm:        sanitize(meta.Comm.String()),
			Process:     sanitize(meta.ProcessName.String()),
			Executable:  strings.TrimSuffix(meta.ExecutablePath.String(), " (deleted)"),
			Service:     envService(meta),
			ContainerID: meta.ContainerID.String(),
			Frames:      frames,
			FrameAddrs:  fAddrs,
			Origin:      int(meta.Origin),
		}
		if b, err := json.Marshal(ev); err == nil {
			if _, werr := r.rawFile.Write(b); werr != nil {
				r.recordWriteErrLocked(fmt.Errorf("jsonl write: %w", werr))
			} else if _, werr := r.rawFile.Write([]byte("\n")); werr != nil {
				r.recordWriteErrLocked(fmt.Errorf("jsonl write: %w", werr))
			}
		} else {
			r.recordWriteErrLocked(fmt.Errorf("jsonl marshal: %w", err))
		}
	}
	r.mu.Unlock()
	return nil
}

func (r *captureReporter) recordWriteErrLocked(err error) {
	if len(r.writeErrs) < 8 {
		r.writeErrs = append(r.writeErrs, err)
	}
	log.Printf("write error: %v", err)
}

func (r *captureReporter) recordWriteErr(err error) {
	r.mu.Lock()
	r.recordWriteErrLocked(err)
	r.mu.Unlock()
}

func (r *captureReporter) Flush() {
	if r.output == "" {
		return
	}
	type kv struct {
		k string
		v int64
	}
	// Snapshot counts under the short critical section so trace ingestion is
	// not blocked by sorting or disk I/O.
	r.mu.Lock()
	list := make([]kv, 0, len(r.counts))
	for k, v := range r.counts {
		list = append(list, kv{k, v})
	}
	r.mu.Unlock()

	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if list[i].v != list[j].v {
			return list[i].v > list[j].v
		}
		return list[i].k < list[j].k
	})
	tmp := r.output + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		r.recordWriteErr(fmt.Errorf("open output tmp: %w", err))
		return
	}
	var writeErr error
	for _, e := range list {
		if _, err := fmt.Fprintf(f, "%s %d\n", e.k, e.v); err != nil {
			writeErr = err
			break
		}
	}
	if cerr := f.Close(); writeErr == nil {
		writeErr = cerr
	}
	if writeErr != nil {
		_ = os.Remove(tmp)
		r.recordWriteErr(fmt.Errorf("write output: %w", writeErr))
		return
	}
	if err := os.Rename(tmp, r.output); err != nil {
		_ = os.Remove(tmp)
		r.recordWriteErr(fmt.Errorf("rename output: %w", err))
		return
	}
	r.flushTimeline()
	r.lastWrite = time.Now()
}

func (r *captureReporter) recordTimelineSample(key string, ts uint64, cpu int) {
	if r.output == "" || ts == 0 {
		return
	}
	if r.tlFirst || ts < r.tlMinTS {
		r.tlMinTS = ts
	}
	if r.tlFirst || ts > r.tlMaxTS {
		r.tlMaxTS = ts
	}
	r.tlFirst = false
	id, ok := r.tlStackIDs[key]
	if !ok {
		id = uint32(len(r.tlStacks))
		r.tlStackIDs[key] = id
		r.tlStacks = append(r.tlStacks, key)
	}
	r.tlSamples = append(r.tlSamples, profiletui.TimelineSample{
		Off:     int64(ts) - int64(r.tlMinTS),
		CPU:     int32(cpu),
		StackID: id,
	})
}

func (r *captureReporter) flushTimeline() {
	r.mu.Lock()
	if r.tlMinTS == 0 || len(r.tlSamples) == 0 {
		r.mu.Unlock()
		return
	}
	// Rebase Off values relative to the current minimum timestamp so early
	// samples are also within [T0, T1].
	samples := make([]profiletui.TimelineSample, len(r.tlSamples))
	copy(samples, r.tlSamples)
	minOff := samples[0].Off
	for i := range samples {
		if samples[i].Off < minOff {
			minOff = samples[i].Off
		}
	}
	if minOff != 0 {
		for i := range samples {
			samples[i].Off -= minOff
		}
	}
	tl := &profiletui.Timeline{
		T0:      int64(r.tlMinTS) + minOff,
		T1:      int64(r.tlMaxTS),
		Stacks:  append([]string(nil), r.tlStacks...),
		Samples: samples,
	}
	r.mu.Unlock()
	if err := profiletui.WriteTimeline(r.output+".tl", tl); err != nil {
		r.recordWriteErr(fmt.Errorf("write timeline: %w", err))
	}
}

func (r *captureReporter) Total() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}

// collectMatchingPIDs scans /proc and returns all live tgid/tid pairs matching
// the capture filters so they can be synchronized immediately at startup.
func collectMatchingPIDs(rep *captureReporter) []libpf.PIDTID {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []libpf.PIDTID
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		// Collect process-level (tgid) entry plus matching threads.
		type cand struct{ pid, tid int }
		cands := []cand{{pid, pid}}
		if len(rep.comms) > 0 {
			// comm filter may match non-leader threads; list task entries.
			if tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid)); err == nil {
				for _, t := range tasks {
					tid, err := strconv.Atoi(t.Name())
					if err == nil && tid != pid {
						cands = append(cands, cand{pid, tid})
					}
				}
			}
		}
		commBytes, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		procComm := strings.TrimSpace(string(commBytes))
		exePath, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		exeBase := filepath.Base(exePath)
		procName := procComm

		for _, c := range cands {
			comm := procComm
			if c.tid != c.pid {
				if tb, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/comm", c.pid, c.tid)); err == nil {
					comm = strings.TrimSpace(string(tb))
				}
			}
			if matchPIDInfo(c.pid, c.tid, rep.pidSet, rep.comms, rep.cgroup, rep.containerIDs, rep.process, comm, procName, exeBase, rep.readCgroup) {
				out = append(out, libpf.PIDTID(uint64(c.pid)<<32|uint64(uint32(c.tid))))
			}
		}
	}
	return out
}

func flagWasSet(names ...string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		for _, n := range names {
			if f.Name == n {
				found = true
			}
		}
	})
	return found
}

func main() {
	usage := `Usage: profile-capture [options]

Examples:
  ./profile-capture -p 12345 -o pid.collapsed
  ./profile-capture -cid a1b2c3d4e5f6 -o container.collapsed
  ./profile-capture -C 'pod6a96cb0b' -o pod.collapsed
  ./profile-capture --t-comm 'php*' --process php -o php.collapsed
  ./profile-capture --tui php.collapsed
  ./profile-capture --svg php.svg php.collapsed

Filters:
  --pid, -p <LIST>             PID/TID list (comma-separated)
  --t-comm, -c <GLOB>          thread name (comm) glob, repeatable (e.g. 'java' skips GC/JIT threads)
  --cgroup, -C <PATTERN>       CPU cgroup path substring/glob
  --container-id, -cid <ID>    container ID or hex prefix (>=6 chars)
  --process, -P <SUBSTR>       process name or exe substring (matches whole process incl. GC/JIT threads)

Run / Output:
  --duration, -i <TIME>        stop after TIME (30s, 3m, or bare seconds); default unlimited (Ctrl-C)
  --output, -o <FILE>          folded stacks (default profile.collapsed; adds .1 before ext if exists)
  --jsonl, -j <FILE>           also write per-sample JSONL events (optional)
  --freq, -F <HZ>              sampling frequency in Hz (default 99, alias: --samples-per-second)
  --include-self, -incs        include the profiler's own process in whole-system capture
  --no-kernel-version-check, -nokvc  skip kernel version check
  --verbose, -v                debug logging
  --help, -h                   show this help

View:
  --tui, -T <FILE.collapsed>   open a saved .collapsed file in interactive TUI viewer
  --svg, -S <OUT.svg> <FILE>   export an interactive SVG flamegraph (adds .1 before .svg if exists)
  --color-scheme, -cs <NAME>   flamegraph colors for --tui / --svg (default grafana):
                               grafana(g), fire(f), neon, pastel, mem, java, red, green,
                               blue, aqua, yellow, purple, orange, pink

  TUI timeline keys (active when companion <file>.tl exists alongside .collapsed):
    1/2/3        set move step size: coarse (~T/50, default) / standard (~T/200) / fine (10ms)
    tab          switch adjusting left/right time edge
    [ / ]        move selected time edge left / right
    { / }        shift whole time window left / right (Shift+[ / Shift+])
    +/-          narrow / widen time window
    c            cycle CPU filter (all CPUs -> CPU0 -> CPU1 ...)
    0            reset time selection and CPU filter to full capture

  Timeline data: each capture writes <output>.tl next to --output. It records
  per-sample timestamps and CPU ids; both TUI and --svg use it when present.
  Plain .collapsed files without .tl still open as static flamegraphs.

  TUI shortcuts:
    v            switch view: flamegraph -> all frames -> Top functions
    ↑/↓, j/k     move to parent/child frame or select row (Top view)
    ←/→, h       move to previous/next sibling frame
    l            switch TUI display language: English <-> 中文 (shown as 中文(l) / en(l))
    enter        zoom/focus selected subtree (in Top view: jump to frames of selected function)
    backspace    zoom out to parent
    r            reset to root view
    /            search function name (live filter while typing; enter to confirm, esc to cancel)
    n / N        jump to next / previous search match
    s            toggle sort by Self / Total (Top view)
    p            copy full path of selected frame to clipboard (OSC 52)
    esc          clear active search; quit only when no search is active
    q, ctrl+c    quit
`
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
	}

	var (
		pidStr        string
		comms         stringList
		cgroup        string
		containerIDs  stringList
		process       string
		tuiFile       string
		svgOut        string
		colorScheme   string
		duration      time.Duration // zero = unlimited (stop with Ctrl-C/SIGTERM)
		output        string
		raw           string
		samplesPerSec int
		noKernelCheck bool
		verbose       bool
		includeSelf   bool
	)

	// Filters
	flag.StringVar(&pidStr, "pid", "", "filter by tgid/tid (comma-separated)")
	flag.StringVar(&pidStr, "p", "", "alias for --pid")
	flag.Var(&comms, "t-comm", "filter by thread name (comm) glob (repeatable, comma-separated)")
	flag.Var(&comms, "c", "alias for --t-comm")
	flag.Var(&comms, "comm", "alias for --t-comm")
	flag.StringVar(&cgroup, "cgroup", "", "filter by CPU cgroup path (substring or glob)")
	flag.StringVar(&cgroup, "C", "", "alias for --cgroup")
	flag.Var(&containerIDs, "container-id", "filter by container ID or hex prefix (>=6 chars)")
	flag.Var(&containerIDs, "cid", "alias for --container-id")
	flag.StringVar(&process, "process", "", "filter by process name/comm/executable substring")
	flag.StringVar(&process, "P", "", "alias for --process")
	flag.StringVar(&tuiFile, "tui", "", "open a .collapsed file in TUI viewer")
	flag.StringVar(&tuiFile, "T", "", "alias for --tui")
	flag.StringVar(&svgOut, "svg", "", "export interactive SVG flamegraph to file (pass .collapsed as argument)")
	flag.StringVar(&svgOut, "S", "", "alias for --svg")
	flag.StringVar(&colorScheme, "color-scheme", "grafana", "flamegraph color scheme: grafana (or g) / fire (or f)")
	flag.StringVar(&colorScheme, "cs", "grafana", "alias for --color-scheme")

	// Run
	flag.Var(durationValue{&duration}, "duration", "capture duration")
	flag.Var(durationValue{&duration}, "i", "alias for --duration")
	flag.IntVar(&samplesPerSec, "freq", 99, "sampling frequency in Hz")
	flag.IntVar(&samplesPerSec, "F", 99, "alias for --freq")
	flag.IntVar(&samplesPerSec, "samples-per-second", 99, "alias for --freq")
	flag.BoolVar(&noKernelCheck, "no-kernel-version-check", false, "disable kernel version check")
	flag.BoolVar(&noKernelCheck, "nokvc", false, "alias for --no-kernel-version-check")
	flag.BoolVar(&includeSelf, "include-self", false, "include the profiler's own process in whole-system capture")
	flag.BoolVar(&includeSelf, "incs", false, "alias for --include-self")

	// Output
	flag.StringVar(&output, "output", "profile.collapsed", "folded stack output file")
	flag.StringVar(&output, "o", "profile.collapsed", "alias for --output")
	flag.StringVar(&raw, "jsonl", "", "also write per-sample JSONL events to file")
	flag.StringVar(&raw, "j", "", "alias for --jsonl")

	// Other
	flag.BoolVar(&verbose, "verbose", false, "enable debug logging")
	flag.BoolVar(&verbose, "v", false, "alias for --verbose")

	// Allow flags to appear after the positional input file (Go's stdlib
	// flag.Parse otherwise stops at the first non-flag argument).
	flag.CommandLine.Parse(reorderFlagsFirst(os.Args[1:]))

	if svgOut != "" || tuiFile != "" {
		if _, err := profiletui.ParseColorSchemeStrict(colorScheme); err != nil {
			log.Fatalf("invalid --color-scheme / -cs: %v", err)
		}
	}

	if svgOut != "" {
		inFile := flag.Arg(0)
		if inFile == "" {
			log.Fatalf("--svg requires the input .collapsed file as an argument, e.g. --svg out.svg foo.collapsed")
		}
		finalSVG, err := nextAvailablePath(svgOut)
		if err != nil {
			log.Fatalf("resolve SVG output path: %v", err)
		}
		cs, _ := profiletui.ParseColorSchemeStrict(colorScheme)
		if err := profiletui.ExportSVGWithScheme(inFile, finalSVG, cs); err != nil {
			log.Fatalf("export SVG failed: %v", err)
		}
		fmt.Printf("wrote %s\n", finalSVG)
		return
	}

	if tuiFile != "" {
		cs, _ := profiletui.ParseColorSchemeStrict(colorScheme)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		model, err := profiletui.BuildModelFromCollapsedWithScheme(ctx, tuiFile, cs)
		if err != nil {
			log.Fatalf("open TUI for %s: %v", tuiFile, err)
		}
		if tl, tlErr := profiletui.ReadTimeline(tuiFile + ".tl"); tlErr == nil {
			model.AttachTimeline(tl)
		}
		if err := profiletui.Run(ctx, model, profiletui.CallerManagedSignals); err != nil {
			log.Fatalf("TUI exited with error: %v", err)
		}
		return
	}

	if strings.TrimSpace(pidStr) == "" && flagWasSet("pid", "p") {
		log.Fatalf("invalid --pid: empty value")
	}
	if len(containerIDs) > 0 && strings.TrimSpace(strings.Join(containerIDs, ",")) == "" {
		log.Fatalf("invalid --container-id: empty value")
	}
	pidSet, err := parsePIDs(pidStr)
	if err != nil {
		log.Fatalf("invalid --pid: %v", err)
	}
	containerIDList, err := parseContainerIDs(containerIDs)
	if err != nil {
		log.Fatalf("invalid --container-id: %v", err)
	}
	if duration < 0 {
		log.Fatalf("invalid --duration: must be >= 0 (0 or omitted = unlimited until Ctrl-C); got %s", duration)
	}
	if samplesPerSec < 1 {
		log.Fatalf("invalid --freq: must be >= 1 (Hz); got %d", samplesPerSec)
	}
	if output == "" {
		log.Fatalf("invalid --output: empty path")
	}
	if fi, err := os.Stat(output); err == nil && fi.IsDir() {
		log.Fatalf("invalid --output %q: is a directory, expected a file path", output)
	}
	if raw != "" {
		if fi, err := os.Stat(raw); err == nil && fi.IsDir() {
			log.Fatalf("invalid --jsonl %q: is a directory, expected a file path", raw)
		}
		absOut, err1 := filepath.Abs(output)
		absRaw, err2 := filepath.Abs(raw)
		if err1 == nil && err2 == nil && absOut == absRaw {
			log.Fatalf("invalid arguments: --output and --jsonl must not point to the same file (%s)", absOut)
		}
	}
	// Preserve existing files: insert .1, .2 before the extension so file types stay intact.
	// Reserve both output and jsonl names up front so they don't collide with each other.
	reserved := map[string]bool{}
	output, err = reserveUniquePath(output, reserved)
	if err != nil {
		log.Fatalf("resolve --output path: %v", err)
	}
	if raw != "" {
		raw, err = reserveUniquePath(raw, reserved)
		if err != nil {
			log.Fatalf("resolve --jsonl path: %v", err)
		}
	}
	log.Printf("output file: %s (companion timeline: %s.tl)", output, output)

	if verbose {
		intlog.SetLevel(slog.LevelDebug)
	}

	// This compatibility branch is intended for older kernels; automatically
	// skip the version check on kernels older than the normal minimum (5.2).
	if !noKernelCheck {
		major, minor, _, err := linux.GetCurrentKernelVersion()
		if err == nil && (major < 5 || (major == 5 && minor < 2)) {
			noKernelCheck = true
		}
	}

	rep, err := newCaptureReporter(pidSet, comms, cgroup, containerIDList, process, output, raw, includeSelf)
	if err != nil {
		log.Fatal(err)
	}

	cfg := &controller.Config{
		Config: config.Config{
			ReporterInterval:       5 * time.Second,
			ReporterJitter:         0.2,
			MonitorInterval:        1 * time.Second,
			TracePollInterval:      50 * time.Millisecond,
			SamplesPerSecond:       samplesPerSec,
			ProbabilisticInterval:  time.Minute,
			ProbabilisticThreshold: tracer.ProbabilisticThresholdMax,
			Tracers:                "all",
			ClockSyncInterval:      3 * time.Minute,
			NoKernelVersionCheck:   noKernelCheck,
			IncludeEnvVars:         "OTEL_SERVICE_NAME",
			ErrorMode:              config.PropagateError,
		},
		Reporter: rep,
	}
	hasFilter := len(pidSet) > 0 || len(comms) > 0 || cgroup != "" || len(containerIDList) > 0 || process != ""
	if cgroup != "" || len(containerIDList) > 0 {
		cfg.CGPrefilter = ptr(tracer.BuildCGPrefilterConfig(cgroup, containerIDList))
		log.Printf("kernel cgroup prefilter enabled: cgroup=%q containers=%d flags=%d", cgroup, len(containerIDList), cfg.CGPrefilter.Flags)
	}
	keepSelfPID := pidSet[os.Getpid()] || includeSelf
	if hasFilter {
		cfg.PIDFilter = func(pid, tid libpf.PID) bool {
			p, t := int(pid), int(tid)
			if p == os.Getpid() && !keepSelfPID {
				return false
			}
			if len(pidSet) > 0 && pidSet[p] {
				return true
			}
			if pidSet[t] {
				return true
			}
			comm := ""
			if tb, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/comm", p, t)); err == nil {
				comm = strings.TrimSpace(string(tb))
			}
			procName := comm
			if tb, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", p)); err == nil {
				procName = strings.TrimSpace(string(tb))
			}
			exeBase := ""
			if link, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", p)); err == nil {
				exeBase = filepath.Base(link)
			}
			return matchPIDInfo(p, t, nil, comms, cgroup, containerIDList, process, comm, procName, exeBase, rep.readCgroup)
		}
		cfg.InitialSyncPIDs = collectMatchingPIDs(rep)
	} else if !keepSelfPID {
		// Whole-system capture: skip our own PID in PID sync notifications so
		// the profiler never profiles itself (its own Go runtime/GC overhead
		// would otherwise dominate idle hosts).
		cfg.PIDFilter = func(pid, tid libpf.PID) bool { return int(pid) != os.Getpid() }
		log.Printf("whole-system capture: excluding profiler's own PID %d (use --include-self to include it)", os.Getpid())
	}
	// FilterErrorFrames is controlled by SendErrorFrames on collector/config.Config.
	cfg.SendErrorFrames = false
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid config: %v", err)
	}

	metrics.Start(noop.Meter{})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctlr := controller.New(cfg)
	startCtx := ctx
	if duration > 0 {
		// Give startup a generous budget; the actual capture timer starts after Start completes.
		var startCancel context.CancelFunc
		startCtx, startCancel = context.WithTimeout(ctx, 2*time.Minute)
		defer startCancel()
	}
	if err := ctlr.Start(startCtx); err != nil {
		log.Fatalf("failed to start profiler: %v", err)
	}

	// Allow background process mapping sync to settle for a short moment before starting the clock.
	syncSettle := 500 * time.Millisecond
	if hasFilter && len(cfg.InitialSyncPIDs) == 0 {
		syncSettle = 2 * time.Second
	}
	time.Sleep(syncSettle)

	if duration > 0 {
		log.Printf("capturing duration=%s (pre-synced %d target PIDs)", duration, len(cfg.InitialSyncPIDs))
	} else {
		log.Printf("capturing until Ctrl-C (pre-synced %d target PIDs)", len(cfg.InitialSyncPIDs))
	}
	runCtx := ctx
	if duration > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, duration)
		defer cancel()
	}
	<-runCtx.Done()
	ctlr.Shutdown()
	stopErr := rep.Close()
	lost, readErr := ctlr.TraceEventStats()
	log.Printf("capture finished: samples=%d lost_samples=%d read_errors=%d output=%s", rep.Total(), lost, readErr, output)
	if stopErr != nil {
		log.Fatalf("failed to write capture output: %v", stopErr)
	}
}

// nextAvailablePath returns path if it does not exist, otherwise inserts .1, .2
// before the file extension (foo.svg -> foo.1.svg) so file associations like
// browser SVG rendering keep working.
func nextAvailablePath(path string) (string, error) {
	return reserveUniquePath(path, map[string]bool{})
}

func numberedPath(path string, n int) string {
	ext := filepath.Ext(path)
	if ext == "" || ext == filepath.Base(path) {
		return fmt.Sprintf("%s.%d", path, n)
	}
	return fmt.Sprintf("%s.%d%s", strings.TrimSuffix(path, ext), n, ext)
}

func reserveUniquePath(path string, reserved map[string]bool) (string, error) {
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return "", fmt.Errorf("path %q is a directory, expected a file path", path)
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		abs, aerr := filepath.Abs(path)
		if aerr != nil {
			abs = path
		}
		if !reserved[abs] {
			reserved[abs] = true
			return path, nil
		}
	}
	for n := 1; ; n++ {
		cand := numberedPath(path, n)
		_, err := os.Stat(cand)
		abs, aerr := filepath.Abs(cand)
		if aerr != nil {
			abs = cand
		}
		if os.IsNotExist(err) && !reserved[abs] {
			reserved[abs] = true
			return cand, nil
		}
	}
}

// reorderFlagsFirst moves flags (and their values) ahead of positional arguments
// so a positional input file can precede trailing flags like --color-scheme.
func reorderFlagsFirst(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" && a != "--" {
			flags = append(flags, a)
			name := strings.TrimLeft(strings.SplitN(a, "=", 2)[0], "-")
			if !strings.Contains(a, "=") {
				if f := flag.Lookup(name); f != nil {
					isBool := false
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok {
						isBool = bf.IsBoolFlag()
					}
					if !isBool && i+1 < len(args) {
						flags = append(flags, args[i+1])
						i++
					}
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func ptr[T any](v T) *T { return &v }
