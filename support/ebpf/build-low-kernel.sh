#!/usr/bin/env bash
# Build the amd64 low-kernel-compatible eBPF blob.
#
# The compatibility build compiles all eBPF sources as a single translation
# unit and strips debug print/coredump branches so the verifier does not hit
# the 1M processed-instruction limit on older kernels (e.g. 4.18).
set -euo pipefail

cd "$(dirname "$0")"

CLANG="${CLANG:-clang-17}"
STRIP="${STRIP:-llvm-strip-17}"
if ! command -v "$STRIP" >/dev/null 2>&1; then
  STRIP="llvm-strip"
fi

OUT="tracer.ebpf.amd64"
TMP="$OUT.tmp"
trap 'rm -f "$TMP"' EXIT

"$CLANG" -target bpf -mcpu=v2 -g -O2 \
  -fno-jump-tables -nostdlib -nostdinc -ffreestanding \
  -Wall -Wextra -Werror \
  -Wno-address-of-packed-member -Wno-unused-label \
  -Wno-sign-compare -Wno-unused-parameter \
  -fno-stack-protector -D__SOURCE_DATE_EPOCH__=0 -std=gnu17 \
  -D__x86_64 -D__x86_64__ \
  -Xclang -fdebug-prefix-map="$PWD=." \
  -Xclang -fmacro-prefix-map="$PWD=." \
  -c all.c -o "$TMP"

"$STRIP" --strip-debug --enable-deterministic-archives "$TMP"
mv -f "$TMP" "$OUT"
trap - EXIT
