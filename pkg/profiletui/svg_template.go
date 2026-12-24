package tui

const svgTemplate = `<svg xmlns="http://www.w3.org/2000/svg" width="__SVG_WIDTH__" height="__SVG_HEIGHT__" viewBox="0 0 __SVG_WIDTH__ __SVG_VIEW_H__" onload="pcInit()" id="pc-svg">
<defs>
  <linearGradient id="bg" x1="0" y1="0" x2="0" y2="1">
    <stop offset="0%" stop-color="#ffffff"/>
    <stop offset="100%" stop-color="#f2f5f9"/>
  </linearGradient>
</defs>
<style>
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
  zoomNode: 0, query: "",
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
    PC.zoomNode = (PC.zoomNode === idx) ? 0 : idx;
    pcRender();
  });

  document.getElementById("pc-frames").addEventListener("mouseover", function (evt) {
    var el = evt.target;
    while (el && (!el.classList || !el.classList.contains("fnode"))) el = el.parentNode;
    if (el) {
      PC.lastHover = parseInt(el.getAttribute("data-i"), 10);
      pcDetails();
    }
  });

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

  // CPU grid: click to toggle, mousedown+drag to sweep, dblclick to isolate, right-click to solo.
  var gridEl = document.getElementById("ext-cpu-grid");
  if (gridEl) {
    gridEl.addEventListener("mousedown", function (evt) {
      var g = evt.target;
      while (g && (!g.classList || !g.classList.contains("ext-cpu"))) g = g.parentNode;
      if (!g) return;
      evt.preventDefault();
      if (evt.button === 2) return;
      var cpu = parseInt(g.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci === undefined) return;
      PC.cpuDrag = { on: !(PC.cpuOn[ci]) };
      pcSetCpu(ci, PC.cpuDrag.on);
      pcRender();
    });
    gridEl.addEventListener("mouseover", function (evt) {
      if (!PC.cpuDrag) return;
      var g = evt.target;
      while (g && (!g.classList || !g.classList.contains("ext-cpu"))) g = g.parentNode;
      if (!g) return;
      var cpu = parseInt(g.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci !== undefined) { pcSetCpu(ci, PC.cpuDrag.on); pcRender(); }
    });
    gridEl.addEventListener("dblclick", function (evt) {
      var g = evt.target;
      while (g && (!g.classList || !g.classList.contains("ext-cpu"))) g = g.parentNode;
      if (!g) return;
      evt.preventDefault();
      var cpu = parseInt(g.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci !== undefined) pcIsolateCpu(ci);
    });
    gridEl.addEventListener("contextmenu", function (evt) {
      evt.preventDefault();
      var g = evt.target;
      while (g && (!g.classList || !g.classList.contains("ext-cpu"))) g = g.parentNode;
      if (!g) return;
      var cpu = parseInt(g.getAttribute("data-cpu"), 10);
      var ci = PC.cpuMap[cpu];
      if (ci !== undefined) pcIsolateCpu(ci);
    });
  }

  function bindBtn(id, fn) {
    var el = document.getElementById(id);
    if (el) el.addEventListener("click", fn);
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
      PC.selLo = 0; PC.selHi = PC.meta.nb - 1; PC.zoomNode = 0;
      for (var j = 0; j < PC.cpuOn.length; j++) pcSetCpu(j, 1);
      pcRender();
    });
  }
  pcRender();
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
  var M = PC.meta, i, b, cntArr = new Float64Array(M.nf);
  for (i = 0; i < PC.nCells; i++) {
    b = PC.cellB[i];
    if (!M.noTime && (b < PC.selLo || b > PC.selHi)) continue;
    if (!PC.cpuOn[PC.cellC[i]]) continue;
    cntArr[PC.cellF[i]] += PC.cellN[i];
  }
  for (i = M.nf - 1; i > 0; i--) {
    var p = PC.parent[i];
    if (p >= 0) cntArr[p] += cntArr[i];
  }
  return cntArr;
}

function pcRender() {
  if (!PC.initialized) return;
  var M = PC.meta, i;
  var cnt = pcRecompute();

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
  var cpuGs = document.querySelectorAll("#ext-cpu-grid g.ext-cpu");
  for (i = 0; i < cpuGs.length; i++) {
    var cpuId = parseInt(cpuGs[i].getAttribute("data-cpu"), 10);
    var idxC = PC.cpuMap[cpuId];
    var v = idxC !== undefined ? perCpu[idxC] : 0;
    var f = peakCpu > 0 ? Math.sqrt(v / peakCpu) : 0;
    var rr = Math.round(255 - 30 * f), gg = Math.round(245 - 160 * f), bb = Math.round(235 - 220 * f);
    var rect = cpuGs[i].querySelector("rect");
    if (rect) rect.setAttribute("fill", "rgb(" + rr + "," + gg + "," + bb + ")");
    if (PC.cpuOn[idxC]) cpuGs[i].classList.remove("off"); else cpuGs[i].classList.add("off");
  }

  // Flamegraph layout
  var focus = PC.zoomNode;
  if (focus >= M.nf || cnt[focus] <= 0) focus = 0;
  var grand = cnt[focus] > 0 ? cnt[focus] : 1;

  var inFocus = new Uint8Array(M.nf);
  inFocus[focus] = 1;
  for (i = focus + 1; i < M.nf; i++) {
    var pp = PC.parent[i];
    if (pp >= 0 && inFocus[pp]) inFocus[i] = 1;
  }

  var xRel = new Float64Array(M.nf), cursor = new Float64Array(M.nf);
  xRel[focus] = 0;
  cursor[focus] = pcSelfOf(cnt, focus);
  for (i = focus + 1; i < M.nf; i++) {
    if (!inFocus[i]) continue;
    var p = PC.parent[i];
    xRel[i] = cursor[p];
    cursor[p] += cnt[i];
  }

  var scale = M.innerW / grand;
  var q = PC.query.toLowerCase();
  var matched = 0;
  for (i = 0; i < PC.nodes.length; i++) {
    var idx = parseInt(PC.nodes[i].getAttribute("data-i"), 10);
    var c = cnt[idx];
    var g = PC.nodes[i];
    if (c <= 0 || !inFocus[idx] || c * scale < M.minW) {
      g.classList.add("hide");
      continue;
    }
    var showG = true;
    if (q.length > 0) {
      if (PC.names[idx].toLowerCase().indexOf(q) >= 0) {
        matched++;
      } else if (!pcHasMatchDesc(idx, q, cnt, M)) {
        showG = false;
      }
    }
    if (!showG) { g.classList.add("hide"); continue; }

    g.classList.remove("hide");
    var x = M.marginX + xRel[idx] * scale;
    var w = c * scale;
    var rect = PC.rects[idx], txt = PC.labels[idx];
    rect.setAttribute("x", x.toFixed(2));
    rect.setAttribute("width", w.toFixed(2));
    if (PC.lightenOf) {
      if (q.length > 0 && PC.names[idx].toLowerCase().indexOf(q) < 0) {
        rect.setAttribute("fill", "#d5dbdb");
      } else if (pcIsAncestorOfFocus(idx, focus)) {
        rect.setAttribute("fill", PC.lightenOf[idx]);
      } else {
        rect.setAttribute("fill", PC.colorOf[idx] || "#e67e22");
      }
    }
    var label = PC.names[idx];
    var maxChars = Math.floor(w / 7.2);
    if (maxChars < 2) txt.textContent = "";
    else if (label.length <= maxChars) txt.textContent = label;
    else txt.textContent = label.slice(0, maxChars - 2) + "..";
    var pct = (100 * c / grand).toFixed(2);
    PC.titles[idx].textContent = label + " (" + Math.round(c) + " samples, " + pct + "%)";
  }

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
  document.getElementById("pc-status").textContent = st;
  PC.lastCnt = cnt; PC.lastGrand = grand;
  pcDetails();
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

function pcSelfOf(cnt, i) {
  var sumKids = 0;
  for (var j = i + 1; j < cnt.length; j++) {
    if (PC.parent[j] === i) sumKids += cnt[j];
  }
  var self = cnt[i] - sumKids;
  return self > 0 ? self : 0;
}

function pcHasMatchDesc(idx, q, cnt, M) {
  for (var j = idx + 1; j < M.nf; j++) {
    var p = PC.parent[j], inside = false;
    while (p >= 0) { if (p === idx) { inside = true; break; } p = PC.parent[p]; }
    if (!inside) break;
    if (cnt[j] > 0 && PC.names[j].toLowerCase().indexOf(q) >= 0) return true;
  }
  return false;
}

function pcDetails() {
  var el = document.getElementById("pc-details");
  if (!el) return;
  if (PC.lastHover === undefined || PC.lastCnt === undefined || PC.lastCnt[PC.lastHover] === undefined) {
    el.textContent = "Click frame to zoom/unzoom. Drag on time bar to select window (drag edges to resize, double-click to reset).";
    return;
  }
  var i = PC.lastHover;
  var pct = (100 * PC.lastCnt[i] / (PC.lastGrand || 1)).toFixed(2);
  el.textContent = PC.names[i] + " — " + Math.round(PC.lastCnt[i]) + " samples (" + pct + "%)";
}
]]></script>
<rect x="0" y="0" width="__SVG_WIDTH__" height="__SVG_HEIGHT__" fill="url(#bg)"/>
<text id="pc-title" x="__MARGINX__" y="24">__TITLE__</text>
<text id="pc-sub" x="__MARGINX__" y="42">__SUBTITLE__</text>
<foreignObject x="__MARGINX__" y="50" width="360" height="28">
  <body xmlns="http://www.w3.org/1999/xhtml" style="margin:0;padding:0;">
    <input id="pc-search-input" type="text" placeholder="Search function..." style="width:230px;font-size:12px;padding:2px 4px;border:1px solid #aaa;border-radius:3px;"/>
    <button id="pc-btn-reset" style="margin-left:6px;font-size:12px;padding:2px 8px;border:1px solid #888;border-radius:3px;background:#f4f6f6;cursor:pointer;">Reset</button>
  </body>
</foreignObject>
<text id="pc-status" x="__RIGHT_X__" y="68" text-anchor="end">__INIT_STATUS__</text>

<g id="pc-timebar">
  <rect id="tl-bg" x="__MARGINX__" y="__HIST_Y__" width="__INNER_W__" height="__TB_H__" fill="#fafafa" stroke="#c8c8c8" stroke-width="0.5"/>
  <g id="pc-hist">__HIST_SVG__</g>
  <rect id="tl-shade-l" x="__MARGINX__" y="__HIST_Y__" width="0" height="__TB_H__" fill="#787878" fill-opacity="0.25" pointer-events="none"/>
  <rect id="tl-shade-r" x="__MARGINX__" y="__HIST_Y__" width="0" height="__TB_H__" fill="#787878" fill-opacity="0.25" pointer-events="none"/>
  <rect id="tl-edge-l" x="__MARGINX__" y="__HIST_Y__" width="3" height="__TB_H__" fill="#285ac8" pointer-events="none" class="hide"/>
  <rect id="tl-edge-r" x="__MARGINX__" y="__HIST_Y__" width="3" height="__TB_H__" fill="#285ac8" pointer-events="none" class="hide"/>
  <rect id="tl-hit" x="__MARGINX__" y="__HIST_Y__" width="__INNER_W__" height="__TB_H__"/>
  <text id="tl-tick-0" x="__MARGINX__" y="__TICK_Y__" font-size="10" fill="#666">__T0_LABEL__</text>
  <text id="tl-tick-1" x="__RIGHT_X__" y="__TICK_Y__" text-anchor="end" font-size="10" fill="#666">__T1_LABEL__</text>
</g>

<text id="pc-details" x="__MARGINX__" y="__DETAILS_Y__" font-size="11" fill="#333">Drag on time bar to select window; click a frame to zoom.</text>
<g id="pc-frames">__RECTS_SVG__</g>

__CPU_PANEL_SVG__
</svg>
`
