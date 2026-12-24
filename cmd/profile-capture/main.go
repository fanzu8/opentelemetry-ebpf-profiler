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
	lastWrite    time.Time
	cacheMu      sync.Mutex
	cgroupCache  map[int]cgroupCacheEntry
}

func newCaptureReporter(pidSet map[int]bool, comms []string, cgroup string, containerIDs []string, process, output, rawPath string) (*captureReporter, error) {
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
	}
	if rawPath != "" {
		f, err := os.OpenFile(rawPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return nil, err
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
	r.Flush()
	r.sym.close()
	if r.rawFile != nil {
		_ = r.rawFile.Sync()
		_ = r.rawFile.Close()
		r.rawFile = nil
	}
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
			_, _ = r.rawFile.Write(b)
			_, _ = r.rawFile.Write([]byte("\n"))
		}
	}
	r.mu.Unlock()
	return nil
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
		log.Printf("open output: %v", err)
		return
	}
	for _, e := range list {
		if _, err := fmt.Fprintf(f, "%s %d\n", e.k, e.v); err != nil {
			break
		}
	}
	_ = f.Close()
	if err := os.Rename(tmp, r.output); err != nil {
		log.Printf("rename output: %v", err)
	}
	r.lastWrite = time.Now()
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
  ./profile-capture --pid 1234 --output pid.collapsed
  ./profile-capture --container-id a1b2c3d4e5f6 --output container.collapsed
  ./profile-capture --cgroup 'pod6a96cb0b' --output pod.collapsed
  ./profile-capture --t-comm 'php*' --output php.collapsed --jsonl php.jsonl
  ./profile-capture --process php --output php.collapsed
  ./profile-capture --t-comm 'php*' --process php --output php.collapsed
  ./profile-capture --tui php.collapsed

Filters:
  --pid, -p <LIST>             PID/TID list (comma-separated)
  --t-comm, -c <GLOB>          thread name (comm) glob, repeatable (e.g. 'java' skips GC/JIT threads)
  --cgroup, -C <PATTERN>       CPU cgroup path substring/glob
  --container-id, -cid <ID>    container ID or hex prefix (>=6 chars)
  --process <SUBSTR>           process name or exe substring (matches whole process incl. GC/JIT threads)

Run / Output:
  --duration, -i <TIME>        duration: 30s, 3m, or bare seconds (default 1m)
  --output, -o <FILE>          folded stacks (default profile.collapsed)
  --jsonl <FILE>               also write per-sample JSONL events (optional)
  --samples-per-second <N>     sampling frequency in Hz (default 99)
  --no-kernel-version-check    skip kernel version check
  --verbose, -v                debug logging
  --help, -h                   show this help

View:
  --tui, -T <FILE.collapsed>   open a saved .collapsed file in interactive TUI viewer

  TUI shortcuts:
    v            switch view: flamegraph -> all frames -> Top functions
    ↑/↓, j/k     move to parent/child frame or select row (Top view)
    ←/→, h/l     move to previous/next sibling frame
    enter        zoom into selected subtree (in Top view: jump to frames of selected function)
    backspace    zoom out to parent
    r            reset to root view
    /            search function name (enter to confirm, esc to cancel)
    n            jump to next search match
    s            toggle sort by Self / Total (Top view)
    q, esc, ctrl+c  quit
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
		duration      = 60 * time.Second
		output        string
		raw           string
		samplesPerSec int
		noKernelCheck bool
		verbose       bool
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
	flag.StringVar(&tuiFile, "tui", "", "open a .collapsed file in TUI viewer")
	flag.StringVar(&tuiFile, "T", "", "alias for --tui")

	// Run
	flag.Var(durationValue{&duration}, "duration", "capture duration")
	flag.Var(durationValue{&duration}, "i", "alias for --duration")
	flag.IntVar(&samplesPerSec, "samples-per-second", 99, "sampling frequency in Hz")
	flag.BoolVar(&noKernelCheck, "no-kernel-version-check", false, "disable kernel version check")

	// Output
	flag.StringVar(&output, "output", "profile.collapsed", "folded stack output file")
	flag.StringVar(&output, "o", "profile.collapsed", "alias for --output")
	flag.StringVar(&raw, "jsonl", "", "also write per-sample JSONL events to file")

	// Other
	flag.BoolVar(&verbose, "verbose", false, "enable debug logging")
	flag.BoolVar(&verbose, "v", false, "alias for --verbose")
	flag.Parse()

	if tuiFile != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		model, err := profiletui.BuildModelFromCollapsed(ctx, tuiFile)
		if err != nil {
			log.Fatalf("open TUI for %s: %v", tuiFile, err)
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

	rep, err := newCaptureReporter(pidSet, comms, cgroup, containerIDList, process, output, raw)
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
	if hasFilter {
		cfg.PIDFilter = func(pid, tid libpf.PID) bool {
			p, t := int(pid), int(tid)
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

	log.Printf("capturing duration=%s (pre-synced %d target PIDs)", duration, len(cfg.InitialSyncPIDs))
	runCtx := ctx
	if duration > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, duration)
		defer cancel()
	}
	<-runCtx.Done()
	ctlr.Shutdown()
	rep.Stop()
	lost, readErr := ctlr.TraceEventStats()
	log.Printf("capture finished: samples=%d lost_samples=%d read_errors=%d output=%s", rep.Total(), lost, readErr, output)
}
