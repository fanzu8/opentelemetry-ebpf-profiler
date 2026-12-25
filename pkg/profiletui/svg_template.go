package tui

const svgTemplate = `<svg xmlns="http://www.w3.org/2000/svg" width="100%" height="__SVG_HEIGHT__" viewBox="0 0 __SVG_WIDTH__ __SVG_VIEW_H__" preserveAspectRatio="xMinYMin meet" style="display:block;width:100%;height:auto;" onload="pcInit()" id="pc-svg">
<defs>
  <linearGradient id="bg" x1="0" y1="0" x2="0" y2="1">
    <stop offset="0%" stop-color="#ffffff"/>
    <stop offset="100%" stop-color="#f2f5f9"/>
  </linearGradient>
</defs>
<style>
  html, body { margin: 0; padding: 0; background: #f2f5f9; overflow-x: hidden; }
  svg { max-width: 100%; }
  text { font-family: Verdana, Arial, sans-serif; font-size: 12px; }
  #pc-title { font-size: 17px; font-weight: bold; fill: #222; }
  #pc-sub { font-size: 11px; fill: #555; }
  #pc-status { font-size: 11px; fill: #1b4f72; font-weight: bold; }
  .fnode:hover { stroke: #000; stroke-width: 1.2px; cursor: pointer; }
  .hide { display: none; }
  #tl-hit { fill: transparent; cursor: crosshair; }
  .ext-cpu rect { stroke: #ffffff; stroke-width: 0.5; cursor: pointer; }
  .ext-cpu text { font-size: 9px; fill: #ffffff; text-anchor: middle; pointer-events: none; }
  .ext-cpu.off rect { fill: #ebebeb !important; stroke: #cdcdcd; }
  .ext-cpu.off text { fill: #aaaaaa; }
  .ext-btn rect { fill: #f0f0f0; stroke: #bebebe; stroke-width: 0.5; cursor: pointer; }
  .ext-btn text { font-size: 10px; fill: #464646; text-anchor: middle; pointer-events: none; }
  .ext-btn:hover rect { fill: #e1e1e1; }
  #cpu-cells-group g.pc-cpu-cell:hover rect { stroke: #111 !important; stroke-width: 1.2px; }
  #cpu-fixed-panel.collapsed #cpu-cells-group,
  #cpu-fixed-panel.collapsed #ext-cpu-all,
  #cpu-fixed-panel.collapsed #ext-cpu-none,
  #cpu-fixed-panel.collapsed #ext-cpu-invert { display: none; }
</style>
<script type="text/ecmascript"><![CDATA[
"use strict";
var PC = {
  meta: __META_JSON__,
  names: __NAMES_JSON__,
  cpus: __CPUS_JSON__,
  parentsB36: "__PARENTS_B36__",
  cellsB36: "__CELLS_B36__",
  initialized: false,
  parent: null, nodes: [], labels: [], titles: [], rects: [],
  cellF: null, cellC: null, cellB: null, cellN: null, nCells: 0,
  selLo: 0, selHi: 0, cpuOn: null, cpuMap: null,
  zoomNode: 0, selected: 0, query: "",
  cpuCollapsed: false,
  dragging: null, cpuDrag: null, colorOf: null
};

function pcB36(s, pos) {
  var v = 0, sign = 1, started = false, c;
  for (; pos < s.length; pos++) {
    c = s.charCodeAt(pos);
    if (c === 32 || c === 9 || c === 10) {
      if (started) return [sign * v, pos + 1];
      continue;
    }
    started = true;
    if (c === 45) { sign = -1; continue; }
    if (c >= 48 && c <= 57) v = v * 36 + (c - 48);
    else if (c >= 97 && c <= 122) v = v * 36 + (c - 87);
    else if (c >= 65 && c <= 90) v = v * 36 + (c - 55);
  }
  return [sign * v, pos];
}

function pcInit() {
  if (PC.initialized) return;
  PC.initialized = true;
  var M = PC.meta, i, pos = 0, r;
  PC.selHi = M.nb - 1;
  PC.cpuOn = new Uint8Array(M.ncpu);
  PC.cpuMap = {};
  for (i = 0; i < M.ncpu; i++) { PC.cpuOn[i] = 1; PC.cpuMap[PC.cpus[i]] = i; }

  var rawP = PC.parentsB36;
  PC.parent = new Int32Array(M.nf);
  var prev = 0;
  for (i = 0; i < M.nf; i++) {
    r = pcB36(rawP, pos); pos = r[1];
    var v = i === 0 ? r[0] : prev + r[0];
    prev = v;
    PC.parent[i] = v - 1;
  }

  var rawC = PC.cellsB36;
  var maxC = Math.floor(rawC.length / 2) + 10;
  PC.cellF = new Int32Array(maxC); PC.cellC = new Int32Array(maxC);
  PC.cellB = new Int32Array(maxC); PC.cellN = new Float64Array(maxC);
  var pf = 0, pc = 0, pb = 0, k = 0;
  pos = 0;
  while (pos < rawC.length && k < maxC) {
    r = pcB36(rawC, pos); pos = r[1]; var df = r[0];
    r = pcB36(rawC, pos); pos = r[1]; var dc = r[0];
    r = pcB36(rawC, pos); pos = r[1]; var db = r[0];
    r = pcB36(rawC, pos); pos = r[1]; var cnt = r[0];
    pf += df; pc += dc; pb += db;
    PC.cellF[k] = pf; PC.cellC[k] = pc; PC.cellB[k] = pb; PC.cellN[k] = cnt; k++;
  }
  PC.nCells = k;

  var gs = document.querySelectorAll("#pc-frames g.fnode");
  for (i = 0; i < gs.length; i++) PC.nodes.push(gs[i]);
  PC.nodes.sort(function (a, b) { return parseInt(a.getAttribute("data-i"), 10) - parseInt(b.getAttribute("data-i"), 10); });
  PC.kidsOf = [];
  for (i = 0; i < M.nf; i++) PC.kidsOf[i] = [];
  for (i = 0; i < M.nf; i++) {
    var pidx = PC.parent[i];
    if (pidx >= 0) PC.kidsOf[pidx].push(i);
  }
  PC.colorOf = []; PC.lightenOf = [];
  for (i = 0; i < PC.nodes.length; i++) {
    var idx = parseInt(PC.nodes[i].getAttribute("data-i"), 10);
    var rect = PC.nodes[i].querySelector("rect");
    var txt = PC.nodes[i].querySelector("text");
    var title = PC.nodes[i].querySelector("title");
    PC.colorOf[idx] = rect.getAttribute("fill");
    PC.lightenOf[idx] = pcLightenHex(PC.colorOf[idx], 15);
    // Align arrays by node index
    PC.rects[idx] = rect; PC.labels[idx] = txt; PC.titles[idx] = title;
  }

  document.getElementById("pc-frames").addEventListener("click", function (evt) {
    if (PC.dragging) return;
    var el = evt.target;
    while (el && (!el.classList || !el.classList.contains("fnode"))) el = el.parentNode;
    if (!el) return;
    var idx = parseInt(el.getAttribute("data-i"), 10);
    PC.selected = idx;
    PC.zoomNode = (PC.zoomNode === idx) ? 0 : idx;
    var keepYTopScroll = pcRootCurrentlyOffscreenBelow();
    pcRender();
    if (keepYTopScroll && typeof window.scrollTo === "function") {
      // Wrapped info pushed the flamegraph out of view: bring the top of selected/path back into view.
      var sc = pcScreenToSvgScale();
      var topScreenY = byIdY("pc-selected-group");
      if (topScreenY !== null) {
        var absDocY = window.pageYOffset !== undefined ? window.pageYOffset : 0;
        var targetDocY = absDocY + topScreenY - 8 * sc;
        window.scrollTo(0, Math.max(0, targetDocY));
        pinCpuPanel();
      }
    }
  });

  // Hover shows a lightweight preview in the selected/path lines without changing
  // the clicked selection; moving away restores the selected node.

  // Time axis interactions
  var hit = document.getElementById("tl-hit");
  hit.addEventListener("mousedown", function (evt) {
    evt.preventDefault();
    var x = pcSvgX(evt);
    var mode = pcHitMode(x);
    if (mode === "left") {
      PC.dragging = { mode: "edge", anchor: PC.selHi, startX: x, moved: false, which: "lo" };
    } else if (mode === "right") {
      PC.dragging = { mode: "edge", anchor: PC.selLo, startX: x, moved: false, which: "hi" };
    } else if (mode === "pan") {
      PC.dragging = { mode: "pan", startX: x, lo: PC.selLo, hi: PC.selHi, moved: false };
    } else {
      var b = pcBucketAtX(x);
      PC.dragging = { mode: "new", anchor: b, startX: x, moved: false };
      PC.selLo = b; PC.selHi = b;
      pcRender();
    }
  });
  hit.addEventListener("mousemove", function (evt) {
    if (PC.dragging) return;
    var m = pcHitMode(pcSvgX(evt));
    hit.style.cursor = m === "pan" ? "move" : (m === "left" || m === "right") ? "ew-resize" : "crosshair";
  });
  hit.addEventListener("dblclick", function (evt) {
    evt.preventDefault();
    PC.dragging = null;
    PC.selLo = 0; PC.selHi = PC.meta.nb - 1;
    pcRender();
  });

  window.addEventListener("mousemove", function (evt) {
    if (!PC.dragging) return;
    var x = pcSvgX(evt), d = PC.dragging;
    if (Math.abs(x - d.startX) > 2) d.moved = true;
    if (d.mode === "pan") {
      var w = d.hi - d.lo;
      var shift = Math.round(((x - d.startX) / PC.meta.innerW) * PC.meta.nb);
      var nl = Math.max(0, Math.min(PC.meta.nb - 1 - w, d.lo + shift));
      PC.selLo = nl; PC.selHi = nl + w;
    } else if (d.mode === "edge") {
      var b = pcBucketAtX(x);
      if (d.which === "lo") { PC.selLo = Math.max(0, Math.min(PC.selHi, b)); }
      else { PC.selHi = Math.min(PC.meta.nb - 1, Math.max(PC.selLo, b)); }
    } else {
      var b = pcBucketAtX(x);
      PC.selLo = Math.min(d.anchor, b);
      PC.selHi = Math.max(d.anchor, b);
    }
    pcRender();
  });

  window.addEventListener("mouseup", function () {
    if (PC.dragging) {
      // A click without moving resets to full range instead of leaving a 1-bucket blank graph.
      if (PC.dragging.mode === "new" && !PC.dragging.moved) {
        PC.selLo = 0; PC.selHi = PC.meta.nb - 1;
      }
      PC.dragging = null;
      pcRender();
    }
    if (PC.cpuDrag) { PC.cpuDrag = null; pcRender(); }
  });

  // Timeline + CPU grid pinned together to the bottom of the browser viewport.
  // Their position never depends on flamegraph height/zoom or page scroll.
  var gridEl = document.getElementById("cpu-fixed-panel");
  var tlEl = document.getElementById("pc-timebar");
  PC.cpuHoverDrag = null;
  function effectiveCpuPanelH() {
    var M = PC.meta;
    return PC.cpuCollapsed ? 22.0 : (M.panelH || 52);
  }
  function pinCpuPanel() {
    if (!gridEl) return;
    var svg = document.getElementById("pc-svg");
    if (!svg || !svg.getBoundingClientRect) return;
    var M = PC.meta;
    var r = svg.getBoundingClientRect();
    var s = r.width ? (r.width / (M.svgW || 1600)) : 1;
    if (!s || s <= 0) s = 1;
    var ph = effectiveCpuPanelH();
    var tlH = M.tlGroupH || 62;
    var gap = 6;
    var dockH = tlH + gap + ph;

    // Ensure the SVG canvas is tall enough that, when scrolled to the very bottom, the lowest
    // flamegraph row is completely above the pinned dock (never permanently hidden behind it).
    var flameBottom = PC.flameBottomY || M.yTop;
    var topClearance = M.yTop + 40;
    var vpSvgH = (window.innerHeight || 0) / s;
    var vbH = Math.ceil(Math.max(flameBottom + dockH + 24, topClearance + dockH + 40, vpSvgH));
    if (PC.curViewH !== vbH) {
      PC.curViewH = vbH;
      svg.setAttribute("viewBox", "0 0 " + (M.svgW || 1600) + " " + vbH);
      svg.setAttribute("height", String(vbH));
      var bgR = document.getElementById("pc-bg");
      if (bgR) bgR.setAttribute("height", String(vbH));
      r = svg.getBoundingClientRect();
      s = r.width ? (r.width / (M.svgW || 1600)) : s;
      if (!s || s <= 0) s = 1;
    }

    var viewBottomY = (window.innerHeight - r.top) / s;
    var cy = viewBottomY - ph - 8;
    var maxCy = vbH - ph - 8;
    if (cy > maxCy) cy = maxCy;
    if (cy < tlH + gap + 4) cy = tlH + gap + 4;
    var ty = cy - gap - tlH;
    gridEl.setAttribute("transform", "translate(0," + cy.toFixed(1) + ")");
    if (tlEl) tlEl.setAttribute("transform", "translate(0," + ty.toFixed(1) + ")");
    gridEl.setAttribute("data-cpu-bottom-y", (cy + ph).toFixed(1));
    if (tlEl) tlEl.setAttribute("data-tl-top-y", ty.toFixed(1));
  }
  function applyCpuFoldState() {
    if (!gridEl) return;
    if (PC.cpuCollapsed) gridEl.classList.add("collapsed");
    else gridEl.classList.remove("collapsed");
    var bgR = document.getElementById("cpu-panel-bg");
    if (bgR) bgR.setAttribute("height", effectiveCpuPanelH().toFixed(1));
    var lbl = document.getElementById("ext-cpu-fold-label");
    if (lbl) lbl.textContent = PC.cpuCollapsed ? "Show" : "Hide";
    var title = document.getElementById("cpu-panel-title");
    if (title) {
      title.textContent = PC.cpuCollapsed
        ? ("CPUs (" + PC.meta.ncpu + ") — collapsed (click Show to expand)")
        : ("CPUs (" + PC.meta.ncpu + ") — click toggle · drag sweep · dbl-click isolate · Ctrl-click solo");
    }
    PC.pinCpuPanel();
  }
  window.addEventListener("scroll", pinCpuPanel);
  window.addEventListener("resize", pinCpuPanel);
  PC.pinCpuPanel = pinCpuPanel;

  if (gridEl) {
    gridEl.addEventListener("mousedown", function (evt) {
      if (evt.target.closest && (evt.target.closest(".ext-btn"))) return;
      var cell = pcFindCpuCell(evt.target);
      if (!cell) return;
      evt.preventDefault();
      var cpu = parseInt(cell.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci === undefined) return;
      if (evt.ctrlKey || evt.metaKey) {
        pcIsolateCpu(ci);
        PC.cpuHoverDrag = null;
        return;
      }
      var nextOn = !(PC.cpuOn[ci] === 1);
      PC.cpuHoverDrag = { on: nextOn };
      pcSetCpu(ci, nextOn);
      pcRender();
      pinCpuPanel();
    });
    gridEl.addEventListener("mouseover", function (evt) {
      if (!PC.cpuHoverDrag) return;
      var cell = pcFindCpuCell(evt.target);
      if (!cell) return;
      var cpu = parseInt(cell.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci === undefined) return;
      pcSetCpu(ci, PC.cpuHoverDrag.on);
      pcRender();
      pinCpuPanel();
    });
    gridEl.addEventListener("dblclick", function (evt) {
      var cell = pcFindCpuCell(evt.target);
      if (!cell) return;
      evt.preventDefault();
      PC.cpuHoverDrag = null;
      var cpu = parseInt(cell.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci !== undefined) pcIsolateCpu(ci);
      pinCpuPanel();
    });
  }
  window.addEventListener("mouseup", function () { PC.cpuHoverDrag = null; });

  function bindBtn(id, fn) {
    var el = document.getElementById(id);
    if (el) el.addEventListener("click", function (evt) { evt.stopPropagation(); fn(); pinCpuPanel(); });
  }
  bindBtn("ext-cpu-all", function () {
    for (var j = 0; j < PC.cpuOn.length; j++) pcSetCpu(j, 1);
    pcRender();
  });
  bindBtn("ext-cpu-none", function () {
    for (var j = 0; j < PC.cpuOn.length; j++) pcSetCpu(j, 0);
    pcRender();
  });
  bindBtn("ext-cpu-invert", function () {
    for (var j = 0; j < PC.cpuOn.length; j++) pcSetCpu(j, PC.cpuOn[j] ? 0 : 1);
    pcRender();
  });
  bindBtn("ext-cpu-fold", function () {
    PC.cpuCollapsed = !PC.cpuCollapsed;
    applyCpuFoldState();
  });

  var si = document.getElementById("pc-search-input");
  if (si) {
    si.addEventListener("input", function () {
      PC.query = si.value || "";
      pcRender();
    });
  }
  var resetBtn = document.getElementById("pc-btn-reset");
  if (resetBtn) {
    resetBtn.addEventListener("click", function () {
      PC.selLo = 0; PC.selHi = PC.meta.nb - 1; PC.zoomNode = 0; PC.selected = 0; PC.query = "";
      if (si) si.value = "";
      for (var j = 0; j < PC.cpuOn.length; j++) pcSetCpu(j, 1);
      pcRender();
    });
  }
  pcRender();
  if (PC.pinCpuPanel) PC.pinCpuPanel();
}

function pcScreenToSvgScale() {
  var svg = document.getElementById("pc-svg");
  if (!svg || !svg.getBoundingClientRect) return 1;
  var r = svg.getBoundingClientRect();
  return r.width ? (r.width / (PC.meta.svgW || 1600)) : 1;
}

function pcRootCurrentlyOffscreenBelow() {
  var svg = document.getElementById("pc-svg");
  if (!svg || !svg.getBoundingClientRect || !window.innerHeight) return false;
  var r = svg.getBoundingClientRect();
  var sc = pcScreenToSvgScale();
  var rootScreenY = r.top + (PC.meta.yTop || 92) * sc;
  // Only consider auto-scrolling if wrapped info is very tall (would push root far below fold).
  var nLines = (92 + ((PC.meta.yTop || 92) - 92)) ;
  return rootScreenY > window.innerHeight - 60 && (PC.meta.yTop || 92) > 320;
}

function byIdY(groupId) {
  var g = document.getElementById(groupId);
  if (!g || !g.getBoundingClientRect) return null;
  return g.getBoundingClientRect().top;
}

function pcFindCpuCell(el) {
  while (el) {
    if (el.getAttribute) {
      var v = el.getAttribute("data-cpu");
      if (v !== null && v !== undefined && v !== "") return el;
    }
    if (el.id === "cpu-fixed-panel") return null;
    el = el.parentNode;
  }
  return null;
}

function pcSetCpu(ci, on) {
  PC.cpuOn[ci] = on ? 1 : 0;
}

function pcIsolateCpu(ci) {
  var onlyThis = true;
  for (var j = 0; j < PC.cpuOn.length; j++) {
    if (j === ci && !PC.cpuOn[j]) onlyThis = false;
    if (j !== ci && PC.cpuOn[j]) onlyThis = false;
  }
  for (var j = 0; j < PC.cpuOn.length; j++) {
    pcSetCpu(j, onlyThis ? 1 : (j === ci ? 1 : 0));
  }
  pcRender();
}

function pcSvgX(evt) {
  var svg = document.getElementById("pc-svg");
  var pt = svg.createSVGPoint();
  pt.x = evt.clientX; pt.y = evt.clientY;
  var ctm = svg.getScreenCTM();
  if (!ctm) return 0;
  return pt.matrixTransform(ctm.inverse()).x;
}
function pcBucketX(b) { return PC.meta.marginX + (b / PC.meta.nb) * PC.meta.innerW; }
function pcBucketAtX(x) {
  var rel = (x - PC.meta.marginX) / PC.meta.innerW;
  return Math.max(0, Math.min(PC.meta.nb - 1, Math.floor(rel * PC.meta.nb)));
}
function pcHitMode(x) {
  var x0 = pcBucketX(PC.selLo), x1 = pcBucketX(PC.selHi + 1);
  if (Math.abs(x - x0) <= 5) return "left";
  if (Math.abs(x - x1) <= 5) return "right";
  if (x >= x0 && x <= x1 && (PC.selLo !== 0 || PC.selHi !== PC.meta.nb - 1)) return "pan";
  return "new";
}
function pcFmtClock(ms, withMs) {
  var tzSec = PC.meta.tzSec || 0;
  var d = new Date(ms + tzSec * 1000);
  function p2(n) { return (n < 10 ? "0" : "") + n; }
  function p3(n) { return (n < 10 ? "00" : (n < 100 ? "0" : "")) + n; }
  var s = p2(d.getUTCHours()) + ":" + p2(d.getUTCMinutes()) + ":" + p2(d.getUTCSeconds());
  return withMs ? s + "." + p3(d.getUTCMilliseconds()) : s;
}

function pcRecompute() {
  var M = PC.meta, i, b;
  var leafCnt = new Float64Array(M.nf);
  for (i = 0; i < PC.nCells; i++) {
    b = PC.cellB[i];
    if (!M.noTime && (b < PC.selLo || b > PC.selHi)) continue;
    if (!PC.cpuOn[PC.cellC[i]]) continue;
    leafCnt[PC.cellF[i]] += PC.cellN[i];
  }
  // Roll up bottom-up (parent index < child index in preorder).
  var cntArr = new Float64Array(M.nf);
  for (i = 0; i < M.nf; i++) cntArr[i] = leafCnt[i];
  for (i = M.nf - 1; i > 0; i--) {
    var p = PC.parent[i];
    if (p >= 0) cntArr[p] += cntArr[i];
  }
  // Self weight = direct sample mass credited to this exact frame (leafCnt),
  // except cells carry exact leaf frame IDs where self sits at node itself in our representation.
  // Compute self = leafCnt[i] clamped to [0, cntArr[i] - childrenSum].
  var childSum = new Float64Array(M.nf);
  for (i = 1; i < M.nf; i++) {
    var pp = PC.parent[i];
    if (pp >= 0) childSum[pp] += cntArr[i];
  }
  var selfArr = new Float64Array(M.nf);
  for (i = 0; i < M.nf; i++) {
    var s = leafCnt[i];
    var maxSelf = cntArr[i] - childSum[i];
    if (s > maxSelf) s = maxSelf;
    if (s < 0) s = 0;
    selfArr[i] = s;
  }
  PC.lastSelf = selfArr;
  return cntArr;
}

function pcRender() {
  if (!PC.initialized) return;
  var M = PC.meta, i;
  var cnt = pcRecompute();

  // Focus & total samples (needed for selected/path percentage and layout).
  var focus = PC.zoomNode;
  if (focus < 0 || focus >= M.nf || cnt[focus] <= 0) focus = 0;
  var grand = cnt[focus] > 0 ? cnt[focus] : 1;
  PC.lastCnt = cnt; PC.lastGrand = grand;

  // Render selected + path lines with wrapping (never truncated), compute dynamic yTop.
  var infoLines = pcRenderInfoLines();
  var nodeYTop = M.baseYTop || 92;
  nodeYTop = 92 + infoLines * 15;
  M.yTop = nodeYTop;

  // Per-bucket histogram respecting CPU filter
  var perB = new Float64Array(M.nb), maxB = 1;
  for (i = 0; i < PC.nCells; i++) {
    if (!PC.cpuOn[PC.cellC[i]]) continue;
    perB[PC.cellB[i]] += PC.cellN[i];
  }
  for (i = 0; i < M.nb; i++) if (perB[i] > maxB) maxB = perB[i];
  var hbars = document.querySelectorAll("#pc-hist rect.hbar");
  for (i = 0; i < hbars.length && i < M.nb; i++) {
    var h = (perB[i] / maxB) * M.histH;
    if (perB[i] > 0 && h < 1) h = 1;
    hbars[i].setAttribute("y", (M.histY + M.histH - h).toFixed(2));
    hbars[i].setAttribute("height", h.toFixed(2));
    hbars[i].setAttribute("width", Math.max(0.5, M.innerW / M.nb).toFixed(2));
  }

  // Selection shading: dim outside, blue handles at edges (no dashed border -> no short white dashes)
  var sx0 = pcBucketX(PC.selLo), sx1 = pcBucketX(PC.selHi + 1);
  var leftShade = document.getElementById("tl-shade-l"), rightShade = document.getElementById("tl-shade-r");
  var edgeL = document.getElementById("tl-edge-l"), edgeR = document.getElementById("tl-edge-r");
  if (leftShade) { leftShade.setAttribute("x", M.marginX); leftShade.setAttribute("width", Math.max(0, sx0 - M.marginX).toFixed(2)); }
  if (rightShade) { rightShade.setAttribute("x", sx1.toFixed(2)); rightShade.setAttribute("width", Math.max(0, M.marginX + M.innerW - sx1).toFixed(2)); }
  if (edgeL) { edgeL.setAttribute("x", (sx0 - 1.5).toFixed(2)); edgeL.classList.remove("hide"); }
  if (edgeR) { edgeR.setAttribute("x", (sx1 - 1.5).toFixed(2)); edgeR.classList.remove("hide"); }

  // Tick labels
  var t0Start = pcFmtClock(M.t0ms, false), t1End = pcFmtClock(M.t0ms + M.span / 1e6, false);
  var tick0 = document.getElementById("tl-tick-0"), tick1 = document.getElementById("tl-tick-1");
  if (tick0) tick0.textContent = M.noTime ? "" : ("start " + t0Start);
  if (tick1) tick1.textContent = M.noTime ? "" : ("end " + t1End);

  // CPU heatmap colors: based on samples per CPU inside current time window
  var perCpu = new Float64Array(M.ncpu), peakCpu = 0;
  for (i = 0; i < PC.nCells; i++) {
    var b = PC.cellB[i];
    if (!M.noTime && (b < PC.selLo || b > PC.selHi)) continue;
    var ci = PC.cellC[i];
    perCpu[ci] += PC.cellN[i];
    if (perCpu[ci] > peakCpu) peakCpu = perCpu[ci];
  }
  var cpuCells = document.querySelectorAll("#cpu-cells-group g.pc-cpu-cell");
  for (i = 0; i < cpuCells.length; i++) {
    var cell = cpuCells[i];
    var cpuId = parseInt(cell.getAttribute("data-cpu"), 10);
    var idxC = PC.cpuMap[cpuId];
    var on = idxC !== undefined && PC.cpuOn[idxC] === 1;
    var v = idxC !== undefined ? perCpu[idxC] : 0;
    var f = peakCpu > 0 ? Math.sqrt(v / peakCpu) : 0;
    var rr, gg, bb;
    if (on) {
      rr = Math.round(252 - 38 * f); gg = Math.round(228 - 118 * f); bb = Math.round(192 - 150 * f);
    } else {
      rr = 229; gg = 232; bb = 232;
    }
    var cr = cell.querySelector("rect");
    var ct = cell.querySelector("text");
    if (cr) { cr.setAttribute("fill", "rgb(" + rr + "," + gg + "," + bb + ")"); cr.setAttribute("opacity", on ? "1" : "0.45"); cr.setAttribute("stroke", on ? "#d35400" : "#999"); }
    if (ct) { ct.setAttribute("fill", on && f > 0.4 ? "#ffffff" : (on ? "#1a252f" : "#888888")); }
  }
  // Flamegraph layout matching TUI renderFlamegraph() exactly:
  // - focus occupies [0, innerW] at depth 0 (y = yTop)
  // - inside each node, Self occupies the leftmost slice, then each child left-to-right in order
  // - every child's width is proportional to cnt / focusTotal
  var scale = M.innerW / grand;
  var minPx = M.minW || 0.5;
  var selfW = PC.lastSelf;
  var kidsArr = PC.kidsOf;

  // Pre-allocate coordinates for all nodes
  var X0 = new Float64Array(M.nf), W0 = new Float64Array(M.nf), D0 = new Int32Array(M.nf);
  var vis = new Uint8Array(M.nf);

  var frameH = M.frameH;
  function layoutNode(n, left, width, depth) {
    W0[n] = width;
    X0[n] = left;
    D0[n] = depth;
    if (cnt[n] <= 0) return;
    var self = selfW[n];
    var cursor = left + self * scale;
    var children = kidsArr[n];
    for (var c = 0; c < children.length; c++) {
      var ch = children[c];
      var cw = cnt[ch] * scale;
      if (cursor + cw > left + width) cw = Math.max(0, left + width - cursor);
      if (cw > 0) {
        layoutNode(ch, cursor, cw, depth + 1);
      }
      cursor += cw;
    }
  }
  layoutNode(focus, 0, grand * scale, 0);

  // Search visibility (dim non-matches like Grafana)
  var q = PC.query.toLowerCase();
  var matched = 0;
  // For search: keep matching stacks visible (ancestors + matches + descendants of matches),
  // and never hide them behind the min-width threshold. Ancestors of matches are lightened;
  // matches and their callees keep their flame colors.
  var keep = new Uint8Array(M.nf);
  var hitSub = new Uint8Array(M.nf);
  if (q.length > 0) {
    var matchedNodes = [];
    for (i = 0; i < M.nf; i++) {
      if (cnt[i] > 0 && PC.names[i].toLowerCase().indexOf(q) >= 0) {
        matched++;
        matchedNodes.push(i);
        hitSub[i] = 1;
        var p = i;
        while (p >= 0) { keep[p] = 1; if (p === focus) break; p = PC.parent[p]; }
      }
    }
    // Mark descendants of matches in preorder (children have larger preorder indices).
    if (matchedNodes.length > 0) {
      var stack = matchedNodes.slice();
      while (stack.length > 0) {
        var n0 = stack.pop();
        var ch = PC.kidsOf[n0] || [];
        for (var k = 0; k < ch.length; k++) {
          keep[ch[k]] = 1;
          hitSub[ch[k]] = 1;
          stack.push(ch[k]);
        }
      }
    }
  }

  // Selected node and its subtree also bypass min-width so clicking a narrow frame
  // immediately reveals all of its callees (same behavior as the TUI).
  var selKeep = new Uint8Array(M.nf);
  if (PC.selected > 0 && PC.selected < M.nf && cnt[PC.selected] > 0) {
    var sp = PC.selected;
    while (sp >= 0) { selKeep[sp] = 1; if (sp === focus) break; sp = PC.parent[sp]; }
    var sstack = [PC.selected];
    while (sstack.length > 0) {
      var sn = sstack.pop();
      selKeep[sn] = 1;
      var sch = PC.kidsOf[sn] || [];
      for (var sc = 0; sc < sch.length; sc++) sstack.push(sch[sc]);
    }
  }

  var maxVisDepth = 0;
  for (i = 0; i < PC.nodes.length; i++) {
    var idx = parseInt(PC.nodes[i].getAttribute("data-i"), 10);
    var g = PC.nodes[i];
    var c = cnt[idx];
    // Only nodes laid out inside the current focus subtree have W0 > 0.
    if (idx !== focus && (c <= 0 || W0[idx] <= 0)) { g.classList.add("hide"); continue; }
    if (idx === focus && c <= 0) { g.classList.add("hide"); continue; }
    if (q.length > 0 && !keep[idx]) { g.classList.add("hide"); continue; }
    // Inside an explicitly zoomed subtree (focus != 0), or for search hits / selected subtree,
    // show every frame down to the leaves just like the TUI (no min-width hiding).
    var exempt = (idx === focus) || (focus !== 0) || (q.length > 0 && keep[idx]) || selKeep[idx];
    if (!exempt && W0[idx] < minPx) { g.classList.add("hide"); continue; }

    g.classList.remove("hide");
    if (D0[idx] > maxVisDepth) maxVisDepth = D0[idx];
    var x = M.marginX + X0[idx];
    var y = nodeYTop + D0[idx] * frameH;
    var bw = exempt ? Math.max(1.5, W0[idx]) : Math.max(0.3, W0[idx]);
    bw = Math.min(bw, M.marginX + M.innerW - x);
    if (bw < 0.2) bw = 0.2;
    var rect = PC.rects[idx], txt = PC.labels[idx];
    rect.setAttribute("x", x.toFixed(2));
    rect.setAttribute("y", y.toFixed(2));
    rect.setAttribute("width", bw.toFixed(2));
    rect.setAttribute("height", (frameH - 1).toFixed(1));
    if (idx === PC.selected) {
      rect.setAttribute("stroke", "#111111");
      rect.setAttribute("stroke-width", "1.4");
    } else {
      rect.setAttribute("stroke", "#ffffff");
      rect.setAttribute("stroke-width", "0.4");
    }
    // Keep text glued inside its frame rect on every render (zoom/filter/window changes).
    txt.setAttribute("x", (x + 3).toFixed(2));
    txt.setAttribute("y", (y + 13).toFixed(2));

    // Colors matching Grafana/TUI rules:
    // - ancestors of zoomed focus are lightened
    // - non-matches during search are grey
    var baseColor = PC.colorOf[idx] || "#e67e22";
    if (q.length > 0 && !hitSub[idx]) {
      // Ancestor on a matching stack path: lighten so the matched frames stand out.
      rect.setAttribute("fill", PC.lightenOf[idx] || baseColor);
    } else if (idx !== focus && pcIsAncestorOfFocus(idx, focus)) {
      rect.setAttribute("fill", PC.lightenOf[idx] || baseColor);
    } else {
      rect.setAttribute("fill", baseColor);
    }

    var label = PC.names[idx];
    var wChars = Math.floor((bw - 6) / 7.4);
    if (wChars < 2) txt.textContent = "";
    else if (label.length <= wChars) txt.textContent = label;
    else txt.textContent = label.slice(0, Math.max(1, wChars - 3)) + "...";
    var pct = (100 * c / grand).toFixed(2);
    PC.titles[idx].textContent = label + " (" + Math.round(c) + " samples, " + pct + "%)";
  }

  // Record flamegraph bottom; timeline + CPU panel stay pinned to the viewport bottom
  // via pinCpuPanel() and never move when the flamegraph changes height.
  PC.flameBottomY = nodeYTop + (maxVisDepth + 1) * frameH;
  // If viewport is currently at/near scroll top, scroll down enough that the flamegraph
  // root isn't hidden beneath a wrapped selected/path block? No: don't hijack user scroll.
  if (PC.pinCpuPanel) PC.pinCpuPanel();

  // Status text
  var st = "";
  if (!M.noTime) {
    var t0 = M.t0ms + (M.span / 1e6) * (PC.selLo / M.nb);
    var t1 = M.t0ms + (M.span / 1e6) * ((PC.selHi + 1) / M.nb);
    st = pcFmtClock(t0, true) + " .. " + pcFmtClock(t1, true) + " (" + ((t1 - t0) / 1000).toFixed(3) + "s)";
  } else {
    st = "static view (no timeline data)";
  }
  var ncpuOn = 0;
  for (i = 0; i < PC.cpuOn.length; i++) ncpuOn += PC.cpuOn[i];
  st += "   |   CPUs: " + ncpuOn + "/" + M.ncpu + " on   |   samples: " + Math.round(grand);
  if (q.length > 0) {
    st += "   |   search '" + PC.query + "': " + matched + " matching frames (click Reset to clear)";
  }
  document.getElementById("pc-status").textContent = st;
}

function pcIsAncestorOfFocus(idx, focus) {
  var p = PC.parent[focus];
  while (p >= 0) { if (p === idx) return true; p = PC.parent[p]; }
  return false;
}

function pcLightenHex(hex, amt) {
  if (!hex || hex.charAt(0) !== "#" || hex.length !== 7) return hex;
  var r = parseInt(hex.substr(1, 2), 16), g = parseInt(hex.substr(3, 2), 16), b = parseInt(hex.substr(5, 2), 16);
  var f = amt / 100;
  r = Math.round(r + (255 - r) * f); g = Math.round(g + (255 - g) * f); b = Math.round(b + (255 - b) * f);
  function h2(v) { var s = Math.max(0, Math.min(255, v)).toString(16); return s.length < 2 ? "0" + s : s; }
  return "#" + h2(r) + h2(g) + h2(b);
}

function pcCharWidth(ch) {
  return ch.codePointAt(0) > 127 ? 2 : 1;
}

function pcDispWidth(s) {
  var w = 0;
  for (var k = 0; k < s.length; k++) w += pcCharWidth(s[k]);
  return w;
}

// Slice fullText into lines that concatenate EXACTLY back to fullText (no lost or added chars).
// Breaks after " > " or space when possible so frame boundaries stay readable; hard-breaks only
// if a single segment exceeds maxW display cells.
function pcWrapText(fullText, maxW) {
  if (fullText === "") return [""];
  var lines = [], pos = 0, n = fullText.length;
  var guard = 0;
  while (pos < n && guard++ <= n + 10) {
    var w = 0, end = pos, lastBreakEnd = -1;
    for (var k = pos; k < n; k++) {
      var cw = pcCharWidth(fullText[k]);
      if (w + cw > maxW && k > pos) break;
      w += cw;
      end = k + 1;
      var ch = fullText[k];
      if (ch === " ") {
        // Prefer breaking after " > " (end of separator) or after any space.
        lastBreakEnd = end;
      }
    }
    if (end >= n) {
      lines.push(fullText.slice(pos));
      break;
    }
    var breakAt = (lastBreakEnd > pos) ? lastBreakEnd : end;
    if (breakAt <= pos) breakAt = Math.min(n, pos + 1);
    lines.push(fullText.slice(pos, breakAt));
    pos = breakAt;
  }
  return lines;
}

function pcFillGroupLines(groupId, lines, firstY, lineH, fontSize) {
  var group = document.getElementById(groupId);
  if (!group) return;
  var SVG_NS = "http://www.w3.org/2000/svg";
  // Keep non-<text> children (e.g. <title>); replace <text> children with fresh ones.
  for (var r = group.children.length - 1; r >= 0; r--) {
    if (group.children[r].tagName && group.children[r].tagName.toLowerCase() === "text") {
      group.removeChild(group.children[r]);
    }
  }
  for (var i = 0; i < lines.length; i++) {
    var tEl = document.createElementNS(SVG_NS, "text");
    tEl.setAttribute("x", String(PC.meta.marginX || 10));
    tEl.setAttribute("y", (firstY + i * lineH).toFixed(1));
    tEl.setAttribute("font-size", String(fontSize));
    tEl.textContent = lines[i];
    group.appendChild(tEl);
  }
}

function pcRenderInfoLines() {
  var M = PC.meta;
  var i = PC.selected;
  if (i === undefined || i < 0 || i >= M.nf || PC.lastCnt === undefined || PC.lastCnt[i] === undefined) {
    i = (PC.zoomNode >= 0 && PC.zoomNode < M.nf) ? PC.zoomNode : 0;
  }
  var val = PC.lastCnt[i] || 0;
  var selfV = (PC.lastSelf && PC.lastSelf[i] !== undefined) ? PC.lastSelf[i] : 0;
  var pct = (100 * val / (PC.lastGrand || 1)).toFixed(2);
  var nKids = (PC.kidsOf && PC.kidsOf[i]) ? PC.kidsOf[i].length : 0;
  var stats = "value: " + Math.round(val) + "  self: " + Math.round(selfV) +
    "  focus: " + pct + "%  children: " + nKids;
  var selFull = "selected: " + PC.names[i] + "   " + stats;

  var parts = [], p = i, guard = 0;
  while (p >= 0 && guard++ <= M.nf) {
    parts.push(PC.names[p]);
    p = PC.parent[p];
  }
  parts.reverse();
  var pathFull = parts.join(" > ");

  var selTitle = document.getElementById("pc-selected-title");
  var pathTitle = document.getElementById("pc-path-title");
  if (selTitle) selTitle.textContent = selFull;
  if (pathTitle) pathTitle.textContent = "path: " + pathFull;

  // Wrap within innerW (~6.8px per char for Verdana 11-12px -> conservative budget).
  var maxW = Math.max(40, Math.floor((M.innerW - 8) / 7.5));
  var selLines = pcWrapText(selFull, maxW);
  var pathLines = pcWrapText("path: " + pathFull, maxW);

  pcFillGroupLines("pc-selected-group", selLines, 92, 15, 12);
  pcFillGroupLines("pc-path-group", pathLines, 92 + selLines.length * 15, 15, 11);
  return selLines.length + pathLines.length;
}
]]></script>
<rect id="pc-bg" x="0" y="0" width="__SVG_WIDTH__" height="__SVG_HEIGHT__" fill="url(#bg)"/>
<text id="pc-title" x="__MARGINX__" y="24">__TITLE__</text>
<text id="pc-sub" x="__MARGINX__" y="42">__SUBTITLE__</text>
<foreignObject x="__MARGINX__" y="50" width="360" height="28">
  <body xmlns="http://www.w3.org/1999/xhtml" style="margin:0;padding:0;">
    <input id="pc-search-input" type="text" placeholder="Search function..." style="width:230px;font-size:12px;padding:2px 4px;border:1px solid #aaa;border-radius:3px;"/>
    <button id="pc-btn-reset" style="margin-left:6px;font-size:12px;padding:2px 8px;border:1px solid #888;border-radius:3px;background:#f4f6f6;cursor:pointer;">Reset</button>
  </body>
</foreignObject>
<text id="pc-status" x="__RIGHT_X__" y="68" text-anchor="end">__INIT_STATUS__</text>
__INFO_SVG__

<g id="pc-frames">__RECTS_SVG__</g>

<g id="pc-timebar" transform="translate(0,__TL_Y__)">
  <rect id="tl-bg" x="__MARGINX__" y="0" width="__INNER_W__" height="__TL_BG_H__" fill="#fafafa" stroke="#c8c8c8" stroke-width="0.8"/>
  <g id="pc-hist">__HIST_SVG__</g>
  <rect id="tl-shade-l" x="__MARGINX__" y="__HIST_Y__" width="0" height="__TB_H__" fill="#787878" fill-opacity="0.25" pointer-events="none"/>
  <rect id="tl-shade-r" x="__MARGINX__" y="__HIST_Y__" width="0" height="__TB_H__" fill="#787878" fill-opacity="0.25" pointer-events="none"/>
  <rect id="tl-edge-l" x="__MARGINX__" y="__HIST_Y__" width="3" height="__TB_H__" fill="#285ac8" pointer-events="none" class="hide"/>
  <rect id="tl-edge-r" x="__MARGINX__" y="__HIST_Y__" width="3" height="__TB_H__" fill="#285ac8" pointer-events="none" class="hide"/>
  <rect id="tl-hit" x="__MARGINX__" y="__HIST_Y__" width="__INNER_W__" height="__TB_H__"/>
  <text id="tl-tick-0" x="__MARGINX__" y="__TICK_Y__" font-size="10" fill="#555">__T0_LABEL__</text>
  <text id="tl-tick-1" x="__RIGHT_X__" y="__TICK_Y__" text-anchor="end" font-size="10" fill="#555">__T1_LABEL__</text>
</g>

<g id="cpu-fixed-panel" transform="translate(0,__CPU_PANEL_Y__)">
  <rect id="cpu-panel-bg" x="0" y="0" width="__SVG_WIDTH__" height="__PANEL_H__" fill="#ffffff" fill-opacity="1" stroke="#5dade2" stroke-width="1.5"/>
  <text id="cpu-panel-title" x="__MARGINX__" y="14" font-size="11" fill="#333" font-weight="bold">CPUs (__NCPU_LABEL__) — click toggle · drag sweep · dbl-click isolate · Ctrl-click solo</text>
  <g id="cpu-panel-btns">
    <g id="ext-cpu-fold" class="ext-btn" style="cursor:pointer"><rect x="__BTN_FOLD_X__" y="2" width="44" height="15" rx="2" fill="#f0f0f0" stroke="#bebebe"/><text id="ext-cpu-fold-label" x="__BTN_FOLD_TX__" y="13" font-size="10" fill="#333" text-anchor="middle" pointer-events="none">Hide</text></g>
    <g id="ext-cpu-all" class="ext-btn" style="cursor:pointer"><rect x="__BTN_ALL_X__" y="2" width="40" height="15" rx="2" fill="#f0f0f0" stroke="#bebebe"/><text x="__BTN_ALL_TX__" y="13" font-size="10" fill="#333" text-anchor="middle" pointer-events="none">All</text></g>
    <g id="ext-cpu-none" class="ext-btn" style="cursor:pointer"><rect x="__BTN_NONE_X__" y="2" width="42" height="15" rx="2" fill="#f0f0f0" stroke="#bebebe"/><text x="__BTN_NONE_TX__" y="13" font-size="10" fill="#333" text-anchor="middle" pointer-events="none">None</text></g>
    <g id="ext-cpu-invert" class="ext-btn" style="cursor:pointer"><rect x="__BTN_INV_X__" y="2" width="46" height="15" rx="2" fill="#f0f0f0" stroke="#bebebe"/><text x="__BTN_INV_TX__" y="13" font-size="10" fill="#333" text-anchor="middle" pointer-events="none">Invert</text></g>
  </g>
  <g id="cpu-cells-group">__CPU_CELLS_SVG__</g>
</g>
</svg>
`
