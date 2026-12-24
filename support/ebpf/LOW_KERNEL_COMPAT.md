# Low-kernel compatibility build (amd64)

This branch carries a degraded eBPF build for older kernels (tested on
Linux 4.18). The main changes are:

- `DEBUG_PRINT` and coredump debug macros are compiled out. On old kernels the
  verifier otherwise processes the debug branches and can hit the 1M
  processed-instruction limit.
- RODATA variables are marked `volatile` and compiled as a single translation
  unit (`all.c`) so they are not constant-folded away.
- `system_config.ebpf.c` keeps a harmless reference to `with_debug_output` so
  the system analysis programs still reference the `.rodata.var` map.

Rebuild the amd64 blob:

```bash
./support/ebpf/build-low-kernel.sh
```

Or from the Makefile:

```bash
make -C support/ebpf low-kernel-amd64
```

Only the amd64 blob is updated here. The rest of the agent can be built with:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
  -buildvcs=false -trimpath -tags 'osusergo,netgo' \
  -o ebpf-profiler-linux-amd64 .
```

Run on older kernels with `-no-kernel-version-check`.

## Single-command ad-hoc capture

`cmd/profile-capture` runs the eBPF tracer in-process and writes folded stacks
directly, without a separate backend process. It supports filtering by PID/TID,
thread name (`--t-comm`), process name/executable substring (`--process`),
cgroup, or container ID.

Build:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
  -buildvcs=false -trimpath -tags 'osusergo,netgo' \
  -o profile-capture ./cmd/profile-capture
```

Capture a specific PID for 3 minutes:

```bash
./profile-capture \
  --pid 12345 \
  --duration 3m \
  --samples-per-second 99 \
  --output /tmp/profile.collapsed \
  --jsonl /tmp/profile.raw.jsonl
```

Capture by process name:

```bash
./profile-capture --process php --duration 3m --output /tmp/php.collapsed
```

Filters follow the same semantics and short aliases as bpfstack:

- `--pid, -p` accepts comma-separated tgid/tid values
- `--t-comm, -c` matches thread name (comm) glob patterns, repeatable/comma-separated
- `--cgroup, -C` matches the CPU cgroup path (substring or glob)
- `--container-id, -cid` accepts comma-separated container IDs or hex prefixes (>= 6 chars)
- `--duration, -i` accepts Go durations (`30s`, `3m`) or bare seconds (`180`)
- `--output, -o`, `--jsonl`, `--verbose, -v`

Examples:

```bash
./profile-capture -cid a1b2c3d4e5f6 -i 3m -o /tmp/c1.collapsed
./profile-capture -C 'pod6a96cb0b' -i 3m -o /tmp/pod.collapsed
./profile-capture --t-comm 'php*' -p 1234,5678 -i 180 -o /tmp/php.collapsed
```
