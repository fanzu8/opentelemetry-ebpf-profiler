// SPDX-License-Identifier: Apache-2.0
// Kernel-side cgroup/container-ID prefilter for CPU stack sampling.
//
// 4.18 compatibility constraints:
//  - Force-inlined into native_tracer_entry (bpf-to-bpf calls would forbid tail calls).
//  - No loops with breaks: compares 8-byte sliding blocks using 64-bit bit tricks
//    (Hakmem-style substring match) so the whole matcher is ~150 instructions per
//    directory level. Total program stays small, stack stays well under 512B.
//
// Safety contract ("never false-negative"):
//  - Early-drop optimization only; passing samples are verified exactly in userspace.
//  - Any read failure or unrepresentable pattern fails open (allows sample through).

#ifndef CG_PREFILTER_H
#define CG_PREFILTER_H

#define CG_CORE __attribute__((preserve_access_index))

struct kernfs_node {
  const char *name;
  struct kernfs_node *parent;
} CG_CORE;

struct cgroup_subsys_state {
  struct cgroup *cgroup;
} CG_CORE;

struct cgroup {
  struct cgroup_subsys_state self;
  struct kernfs_node *kn;
} CG_CORE;

struct css_set {
  struct cgroup_subsys_state *subsys[1];
  struct cgroup *dfl_cgrp;
} CG_CORE;

struct task_struct {
  struct css_set *cgroups;
} CG_CORE;

#define CG_PREFILTER_FLAG_CGROUP 1u
#define CG_PREFILTER_FLAG_CONT   2u

struct cg_literal {
  u64 value; // byte 0 in LSB: value & 0xff == s[0]
  u64 mask;  // low 8*len bits set (len <= 8)
  u32 len;
  u32 pad;
};

struct cg_prefilter_cfg {
  u32 flags;
  u32 pad;
  struct cg_literal cg;     // --cgroup literal needle (len 3..8)
  struct cg_literal cont;   // single --container-id prefix (len 6..8)
};

struct cg_scan_state {
  u64 kn;     // current kernfs_node cursor
  u64 next;   // helper read scratch
  u64 nm;     // name string pointer
  u64 chunk[6]; // 48 bytes of directory name in 6 u64 words
  u64 cg[3];    // cpu, memory, dfl_cgrp
  u64 mcg, mc0, ncg, n0;
  u32 e_gc, e_0;
  u32 found;    // bit0 = cg found, bit8 = cont found
  u32 err;      // nonzero = fail-open
  u32 flags;
  u32 off_cgroups, off_subsys0, off_css_cg, off_kn, off_parent, off_name, off_dfl;
};

struct cg_prefilter_cfg_map {
  __uint(type, BPF_MAP_TYPE_ARRAY);
  __type(key, u32);
  __type(value, struct cg_prefilter_cfg);
  __uint(max_entries, 1);
} cg_prefilter_cfg SEC(".maps");

struct cg_scan_state_map {
  __uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
  __type(key, u32);
  __type(value, struct cg_scan_state);
  __uint(max_entries, 1);
} cg_scan_state SEC(".maps");

#define CG_IS_ZERO(x) ((((x) | (0ULL - (x))) >> 63) ^ 1ULL)

// Match a 8-byte-or-smaller needle inside a 32-byte window stored as 4 u64 little-endian
// chunks (c[0]=bytes0..7, c[1]=8..15, c[2]=16..23, c[3]=24..31). For 8-byte needles, a
// cross-word 64-bit shift merges adjacent chunks. Unrolled 3 shift positions.

#define CG_HIT_PAIR(A, B, val, msk)                                                               \
  ({                                                                                              \
    u64 _w0 = (A), _w1 = (B), _h = 0;                                                             \
    _h |= CG_IS_ZERO((_w0 & (msk)) ^ (val));                                                      \
    _h |= CG_IS_ZERO((((_w0 >> 8) | (_w1 << 56)) & (msk)) ^ (val));                               \
    _h |= CG_IS_ZERO((((_w0 >> 16) | (_w1 << 48)) & (msk)) ^ (val));                              \
    _h |= CG_IS_ZERO((((_w0 >> 24) | (_w1 << 40)) & (msk)) ^ (val));                              \
    _h |= CG_IS_ZERO((((_w0 >> 32) | (_w1 << 32)) & (msk)) ^ (val));                              \
    _h |= CG_IS_ZERO((((_w0 >> 40) | (_w1 << 24)) & (msk)) ^ (val));                              \
    _h |= CG_IS_ZERO((((_w0 >> 48) | (_w1 << 16)) & (msk)) ^ (val));                              \
    _h |= CG_IS_ZERO((((_w0 >> 56) | (_w1 << 8)) & (msk)) ^ (val));                               \
    _h;                                                                                           \
  })

#define CG_HAS_NEEDLE(st, val, msk)                                                               \
  (CG_HIT_PAIR((st)->chunk[0], (st)->chunk[1], val, msk) |                                        \
   CG_HIT_PAIR((st)->chunk[1], (st)->chunk[2], val, msk) |                                        \
   CG_HIT_PAIR((st)->chunk[2], (st)->chunk[3], val, msk) |                                        \
   CG_HIT_PAIR((st)->chunk[3], (st)->chunk[4], val, msk))

static __attribute__((always_inline)) inline void cg_check_kn_name(struct cg_scan_state *st) {
  if (!st->nm || st->err) {
    return;
  }
  if (bpf_probe_read((st)->chunk, 40, (const void *)st->nm) != 0) {
    st->err = 1;
    return;
  }
  // Fail open if directory name has no NUL byte within the first 39 bytes.
  // haszero(v) = (v - 0x0101010101010101) & ~v & 0x8080808080808080 (branchless).
  u64 _hz = ((st->chunk[0] - 0x0101010101010101ULL) & ~(st->chunk[0]) & 0x8080808080808080ULL) |
            ((st->chunk[1] - 0x0101010101010101ULL) & ~(st->chunk[1]) & 0x8080808080808080ULL) |
            ((st->chunk[2] - 0x0101010101010101ULL) & ~(st->chunk[2]) & 0x8080808080808080ULL) |
            ((st->chunk[3] - 0x0101010101010101ULL) & ~(st->chunk[3]) & 0x8080808080808080ULL) |
            ((st->chunk[4] & 0x00ffffffffffffffULL) - 0x0001010101010101ULL);
  // Check last word cleanly: low 7 bytes of chunk[4] (bytes 32..38) must contain a zero or earlier bytes already did.
  u64 _w4 = st->chunk[4] & 0x00ffffffffffffffULL;
  u64 _hz4 = ((_w4 - 0x0001010101010101ULL) & ~_w4 & 0x0080808080808080ULL) | ((st->chunk[4] >> 56) == 0 ? 0x80ULL : 0ULL);
  _hz = ((st->chunk[0] - 0x0101010101010101ULL) & ~(st->chunk[0]) & 0x8080808080808080ULL) |
        ((st->chunk[1] - 0x0101010101010101ULL) & ~(st->chunk[1]) & 0x8080808080808080ULL) |
        ((st->chunk[2] - 0x0101010101010101ULL) & ~(st->chunk[2]) & 0x8080808080808080ULL) |
        ((st->chunk[3] - 0x0101010101010101ULL) & ~(st->chunk[3]) & 0x8080808080808080ULL) | _hz4;
  if (_hz == 0) {
    st->err = 1;
    return;
  }
  if (st->e_gc) {
    if (CG_HAS_NEEDLE(st, st->ncg, st->mcg)) st->found |= 1u;
  }
  if (st->e_0) {
    if (CG_HAS_NEEDLE(st, st->n0, st->mc0)) st->found |= (1u << 8);
  }
}

#define CG_HOP_LEVEL(st)                                                                           \
  do {                                                                                             \
    if ((st)->kn != 0 && !(st)->err) {                                                             \
      u64 _kn = (st)->kn;                                                                          \
      if (bpf_probe_read(&(st)->next, 8, (const void *)(_kn + (st)->off_parent)) != 0) {           \
        (st)->err = 1;                                                                             \
      } else if (bpf_probe_read(&(st)->nm, 8, (const void *)(_kn + (st)->off_name)) != 0) {        \
        (st)->err = 1;                                                                             \
      } else {                                                                                     \
        cg_check_kn_name(st);                                                                      \
        (st)->kn = (_kn == (st)->next) ? 0 : (st)->next;                                           \
      }                                                                                            \
    }                                                                                              \
  } while (0)

// Walk a cgroup chain (max 6 levels; typical container cgroup depth is 2..4).
static __attribute__((always_inline)) inline void cg_walk_chain(struct cg_scan_state *st, u64 cg_addr) {
  st->kn = 0;
  if (cg_addr != 0 && !(st)->err) {
    if (bpf_probe_read(&st->kn, 8, (const void *)(cg_addr + st->off_kn)) != 0) {
      st->err = 1;
    }
  }
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  CG_HOP_LEVEL(st);
  if (st->kn != 0) {
    st->err = 1; // deeper than 10 levels: fail-open
  }
}

#define CG_LOAD_CONTROLLER_CG(st, t_addr, slot_num, out_arr_idx)                                   \
  do {                                                                                             \
    (st)->kn = 0;                                                                                  \
    if (bpf_probe_read(&(st)->next, 8, (const void *)((t_addr) + (st)->off_cgroups)) != 0) {       \
      (st)->err = 1;                                                                               \
    } else if ((st)->next != 0) {                                                                  \
      u64 _css = 0, _cg = 0;                                                                       \
      if (bpf_probe_read(&_css, 8, (const void *)((st)->next + (st)->off_subsys0 + (slot_num) * 8)) != 0) { \
        (st)->err = 1;                                                                             \
      } else if (_css != 0) {                                                                      \
        if (bpf_probe_read(&_cg, 8, (const void *)(_css + (st)->off_css_cg)) != 0) {               \
          (st)->err = 1;                                                                           \
        }                                                                                          \
      }                                                                                            \
      (st)->cg[out_arr_idx] = _cg;                                                                 \
    }                                                                                              \
  } while (0)

static __attribute__((always_inline)) inline bool cg_prefilter_allow(void) {
  u32 key = 0;
  struct cg_prefilter_cfg *cfg = bpf_map_lookup_elem(&cg_prefilter_cfg, &key);
  if (!cfg || cfg->flags == 0) {
    return true;
  }
  struct cg_scan_state *st = bpf_map_lookup_elem(&cg_scan_state, &key);
  if (!st) {
    return true;
  }

  st->mcg = cfg->cg.mask; st->ncg = cfg->cg.value;
  st->mc0 = cfg->cont.mask; st->n0 = cfg->cont.value;
  st->e_gc = 1u - (u32)CG_IS_ZERO(st->mcg);
  st->e_0 = 1u - (u32)CG_IS_ZERO(st->mc0);
  st->flags = cfg->flags;
  st->found = 0;
  st->err = 0;
  st->cg[0] = 0; st->cg[1] = 0; st->cg[2] = 0;

  struct task_struct *t = (struct task_struct *)bpf_get_current_task();
  u64 task_addr = (u64)t;
  st->off_cgroups = __builtin_preserve_field_info(t->cgroups, 0);
  st->off_subsys0 = __builtin_preserve_field_info(((struct css_set *)0)->subsys[0], 0);
  st->off_css_cg = __builtin_preserve_field_info(((struct cgroup_subsys_state *)0)->cgroup, 0);
  st->off_kn = __builtin_preserve_field_info(((struct cgroup *)0)->kn, 0);
  st->off_parent = __builtin_preserve_field_info(((struct kernfs_node *)0)->parent, 0);
  st->off_name = __builtin_preserve_field_info(((struct kernfs_node *)0)->name, 0);
  st->off_dfl = __builtin_preserve_field_info(((struct css_set *)0)->dfl_cgrp, 0);

  // Check v1 cpu (slot 1), v1 memory (slot 4), and v2 unified (dfl_cgrp).
  CG_LOAD_CONTROLLER_CG(st, task_addr, 1, 0);
  CG_LOAD_CONTROLLER_CG(st, task_addr, 4, 1);

  {
    u64 set = 0, dfl = 0;
    if (bpf_probe_read(&set, 8, (const void *)(task_addr + st->off_cgroups)) == 0 && set != 0) {
      if (bpf_probe_read(&dfl, 8, (const void *)(set + st->off_dfl)) == 0) {
        st->cg[2] = dfl;
      }
    }
  }

  cg_walk_chain(st, st->cg[0]);
  cg_walk_chain(st, st->cg[1]);
  cg_walk_chain(st, st->cg[2]);

  st = bpf_map_lookup_elem(&cg_scan_state, &key);
  cfg = bpf_map_lookup_elem(&cg_prefilter_cfg, &key);
  if (!st || !cfg || st->err) {
    return true; // fail-open
  }

  u32 found = st->found;
  if ((cfg->flags & CG_PREFILTER_FLAG_CGROUP) && !(found & 1u)) {
    return false;
  }
  if ((cfg->flags & CG_PREFILTER_FLAG_CONT) && !(found & (1u << 8))) {
    return false;
  }
  return true;
}

#endif // CG_PREFILTER_H
