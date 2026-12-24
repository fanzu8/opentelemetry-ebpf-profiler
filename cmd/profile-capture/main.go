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
	pidSet       map[int]bool
	comms        []string
	cgroup       string
	containerIDs []string
	process      string
	service      string
	output       string
	rawPath      string
	rawFile      *os.File
	counts       map[string]int64
	total        int64
	lastWrite    time.Time
	cacheMu      sync.Mutex
	cgroupCache  map[int]cgroupCacheEntry
}

func newCaptureReporter(pidSet map[int]bool, comms []string, cgroup string, containerIDs []string, process, service, output, rawPath string) (*captureReporter, error) {
	r := &captureReporter{
		pidSet:       pidSet,
		comms:        comms,
		cgroup:       cgroup,
		containerIDs: containerIDs,
		process:      strings.ToLower(process),
		service:      strings.ToLower(service),
		output:       output,
		rawPath:      rawPath,
		counts:       make(map[string]int64),
		cgroupCache:  make(map[int]cgroupCacheEntry),
	}
	if rawPath != "" {
		f, err := os.OpenFile(rawPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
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
	if len(r.pidSet) > 0 && !r.pidSet[int(meta.PID)] && !r.pidSet[int(meta.TID)] {
		return false
	}
	if !matchComm(r.comms, meta.Comm.String()) {
		return false
	}
	if r.cgroup != "" || len(r.containerIDs) > 0 {
		content, err := r.readCgroup(int(meta.PID))
		if err != nil {
			return false
		}
		if r.cgroup != "" && !cgroupMatches(content, r.cgroup) {
			return false
		}
		if len(r.containerIDs) > 0 && !cgroupMatchesContainerID(content, r.containerIDs) {
			return false
		}
	}
	svc := envService(meta)
	if svc == "" {
		svc = meta.APMServiceName
	}
	if r.service != "" && !strings.Contains(strings.ToLower(svc), r.service) {
		return false
	}
	if r.process != "" {
		names := []string{
			meta.ProcessName.String(),
			meta.Comm.String(),
			filepath.Base(meta.ExecutablePath.String()),
		}
		found := false
		for _, n := range names {
			if strings.Contains(strings.ToLower(n), r.process) {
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

func (r *captureReporter) frames(trace *libpf.Trace) []string {
	frames := make([]string, 0, len(trace.Frames))
	// The eBPF unwinder reports frames leaf-to-root; reverse them so the
	// folded output is root-to-leaf as expected by flamegraph tools.
	for i := len(trace.Frames) - 1; i >= 0; i-- {
		frame := trace.Frames[i].Value()
		name := frame.FunctionName.String()
		if name == "" {
			if frame.Mapping.Valid() {
				mf := frame.Mapping.Value().File.Value().FileName.String()
				if mf != "" {
					name = fmt.Sprintf("%s+0x%x", filepath.Base(mf), uint64(frame.AddressOrLineno))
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
	frames := r.frames(trace)
	if len(frames) == 0 {
		return nil
	}
	label := envService(meta)
	if label == "" {
		label = meta.ProcessName.String()
	}
	if label == "" {
		label = meta.Comm.String()
	}
	if label == "" {
		label = fmt.Sprintf("pid-%d", meta.PID)
	}
	key := sanitize(label) + ";" + strings.Join(frames, ";")

	r.mu.Lock()
	r.counts[key]++
	r.total++
	if r.rawFile != nil {
		ev := rawEvent{
			Timestamp:   uint64(meta.Timestamp),
			PID:         int(meta.PID),
			TID:         int(meta.TID),
			Comm:        sanitize(meta.Comm.String()),
			Process:     sanitize(meta.ProcessName.String()),
			Executable:  meta.ExecutablePath.String(),
			Service:     envService(meta),
			ContainerID: meta.ContainerID.String(),
			Frames:      frames,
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
	r.mu.Lock()
	defer r.mu.Unlock()
	type kv struct {
		k string
		v int64
	}
	list := make([]kv, 0, len(r.counts))
	for k, v := range r.counts {
		list = append(list, kv{k, v})
	}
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

func main() {
	usage := `Usage: profile-capture [options]

Filters:
  --pid, -p <LIST>             PID/TID list (comma-separated)
  --comm, -c <GLOB>            comm glob, repeatable (e.g. 'php*')
  --cgroup, -C <PATTERN>       CPU cgroup path substring/glob
  --container-id, -cid <ID>    container ID or hex prefix (>=6 chars)
  --process <SUBSTR>           process name/comm/exe substring
  --service <SUBSTR>           OTEL_SERVICE_NAME substring

Run / Output:
  --duration, -i <TIME>        duration: 30s, 3m, or bare seconds (default 1m)
  --output, -o <FILE>          folded stacks (default profile.collapsed)
  --raw, -r <FILE>             raw JSONL events (optional)
  --samples-per-second <N>     sampling frequency in Hz (default 20)
  --no-kernel-version-check    skip kernel version check
  --verbose, -v                debug logging
  --help, -h                   show this help

Examples:
  sudo profile-capture -p 1234 -i 60 -o /tmp/pid.collapsed
  sudo profile-capture -cid a1b2c3d4e5f6 -i 3m -o /tmp/container.collapsed
  sudo profile-capture -C 'pod6a96cb0b' -i 3m -o /tmp/pod.collapsed
  sudo profile-capture -c 'php*' -i 180 -o /tmp/php.collapsed -r /tmp/php.jsonl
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
		service       string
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
	flag.Var(&comms, "comm", "filter by comm glob (repeatable, comma-separated)")
	flag.Var(&comms, "c", "alias for --comm")
	flag.StringVar(&cgroup, "cgroup", "", "filter by CPU cgroup path (substring or glob)")
	flag.StringVar(&cgroup, "C", "", "alias for --cgroup")
	flag.Var(&containerIDs, "container-id", "filter by container ID or hex prefix (>=6 chars)")
	flag.Var(&containerIDs, "cid", "alias for --container-id")
	flag.StringVar(&process, "process", "", "filter by process name/comm/executable substring")
	flag.StringVar(&service, "service", "", "filter by OTEL_SERVICE_NAME substring")

	// Run
	flag.Var(durationValue{&duration}, "duration", "capture duration")
	flag.Var(durationValue{&duration}, "i", "alias for --duration")
	flag.IntVar(&samplesPerSec, "samples-per-second", 20, "sampling frequency in Hz")
	flag.BoolVar(&noKernelCheck, "no-kernel-version-check", false, "disable kernel version check")

	// Output
	flag.StringVar(&output, "output", "profile.collapsed", "folded stack output file")
	flag.StringVar(&output, "o", "profile.collapsed", "alias for --output")
	flag.StringVar(&raw, "raw", "", "optional raw JSONL event output file")
	flag.StringVar(&raw, "r", "", "alias for --raw")

	// Other
	flag.BoolVar(&verbose, "verbose", false, "enable debug logging")
	flag.BoolVar(&verbose, "v", false, "alias for --verbose")
	flag.Parse()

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

	rep, err := newCaptureReporter(pidSet, comms, cgroup, containerIDList, process, service, output, raw)
	if err != nil {
		log.Fatal(err)
	}

	cfg := &controller.Config{
		Config: config.Config{
			ReporterInterval:       5 * time.Second,
			ReporterJitter:         0.2,
			MonitorInterval:        5 * time.Second,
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
	// FilterErrorFrames is controlled by SendErrorFrames on collector/config.Config.
	cfg.SendErrorFrames = false
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid config: %v", err)
	}

	metrics.Start(noop.Meter{})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, duration)
		defer cancel()
	}

	ctlr := controller.New(cfg)
	if err := ctlr.Start(ctx); err != nil {
		log.Fatalf("failed to start profiler: %v", err)
	}
	log.Printf("capturing pid=%v comm=%v cgroup=%q container_ids=%v process=%q service=%q duration=%s",
		pidStr, comms, cgroup, containerIDList, process, service, duration)
	<-ctx.Done()
	ctlr.Shutdown()
	rep.Stop()
	log.Printf("capture finished: samples=%d output=%s", rep.Total(), output)
}
