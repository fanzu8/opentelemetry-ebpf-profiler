// Copyright 2026 The HuaTuo Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package tui renders profiling stacks in an interactive terminal viewer.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	defaultWidth  = 100
	defaultHeight = 30
)

type viewMode uint8

const (
	viewGraph viewMode = iota
	viewFrames
	viewTopTable
)

// Node is one flamegraph frame.
// Level is the depth from the original synthetic root, even when that root is removed.
// Value is inclusive sample weight and Self is exclusive sample weight.
type Node struct {
	Label    string
	Level    int64
	Value    int64
	Self     int64
	Parent   *Node
	Children []*Node
}

// SignalOwnership indicates whether the command already handles interrupt and termination.
type SignalOwnership uint8

const (
	CallerManagedSignals SignalOwnership = iota
	ViewerManagedSignals
)

// Run opens the terminal viewer. A nil model opens an empty viewer.
func Run(ctx context.Context, model *Model, ownership SignalOwnership) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if model == nil {
		model = newModel(treeNodes{{Label: "empty"}})
	}
	if model.fileName == "" {
		// Fallback: extract basename from summary "file=xxx.collapsed" if present.
		if idx := strings.Index(model.summary, "file="); idx >= 0 {
			rest := model.summary[idx+5:]
			if sp := strings.IndexByte(rest, ' '); sp > 0 {
				rest = rest[:sp]
			}
			model.fileName = strings.TrimSpace(rest)
		}
	}

	ctx, cancel := context.WithCancel(ctx)

	// Program.Send can race with capture cancellation without blocking shutdown.
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithContext(ctx), tea.WithoutSignalHandler())
	defer cancel()
	if ownership == ViewerManagedSignals {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(signals)

		done := make(chan struct{})
		go func() {
			defer close(done)
			select {
			case <-ctx.Done():
			case sig := <-signals:
				if sig == syscall.SIGINT {
					program.Send(tea.InterruptMsg{})
				} else {
					program.Quit()
				}
			}
		}()
		defer func() {
			cancel()
			<-done
		}()
	}

	_, err := program.Run()
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) && errors.Is(err, tea.ErrProgramKilled) {
		return ctx.Err()
	}
	return err
}

// treeNodes lists a root and its descendants in preorder.
type treeNodes []*Node

func (nodes treeNodes) root() *Node {
	if len(nodes) == 0 {
		return nil
	}
	return nodes[0]
}

// Model is the Bubble Tea state for the flamegraph viewer.
type Model struct {
	view        viewMode
	tree        treeNodes
	visible     treeNodes
	cursor      int
	offset      int
	width       int
	height      int
	searching   bool
	query       string
	lastSearch  string
	matches     map[*Node]bool
	topTable    *topTableModel
	summary     string
	quitting    bool
	exactSearch bool

	// Timeline state (present only when a companion .tl file was loaded).
	tl             *Timeline
	tlBuckets      int
	tlGear         int // 1=coarse (50 steps), 2=standard (200 steps), 3=fine (800 steps or sample interval)
	tlLo, tlHi     int
	tlCPUFilter    int     // -1 = all CPUs
	tlAnchorLeft   bool    // false: adjust right edge by default; true: adjust left edge
	tlCols         []int64 // per-bucket totals for the histogram
	baseSummary    string
	ctx            context.Context
	colorScheme    ColorScheme
	clipOut        io.Writer // defaults to os.Stdout in Run; injectable for tests
	lastCopied     string    // last full path copied via 'p' (for status feedback & tests)
	copyNotice     string    // transient status note shown in footer after copy
	tlRangeSamples int64     // sample count in selected time/CPU window
	lang           int       // langEN (default) or langZH; toggled with 'l'
	fileName       string    // name of the currently opened .collapsed file
}

// newModel takes ownership of nodes in preorder.
func newModel(nodes treeNodes) *Model {
	return &Model{
		tree:    nodes,
		visible: nodes,
		width:   defaultWidth,
		height:  defaultHeight,
		matches: map[*Node]bool{},
	}
}

func (m Model) Init() tea.Cmd { //nolint:gocritic // Update returns Model values to Bubble Tea.
	return nil
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) { //nolint:gocritic // Update returns Model values to Bubble Tea.
	var cmd tea.Cmd
	switch typed := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = typed.Width
		m.height = typed.Height
		m.clampCursor()
	case tea.KeyMsg:
		switch {
		case m.searching:
			m.updateSearch(typed)
		default:
			cmd = m.updateKey(typed)
		}
	}
	return m, cmd
}

func (m *Model) copySelectedPath() {
	full := ""
	if m.view == viewTopTable && m.topTable != nil {
		if len(m.topTable.rows) > 0 && m.topTable.cursor >= 0 && m.topTable.cursor < len(m.topTable.rows) {
			full = m.topTable.rows[m.topTable.cursor].name
		}
	} else if n := m.selectedNode(); n != nil {
		// Copy full unescaped path (labels joined by " > "), never the truncated display string.
		labels := make([]string, 0, 16)
		for cur := n; cur != nil; cur = cur.Parent {
			labels = append(labels, cur.Label)
		}
		slices.Reverse(labels)
		full = strings.Join(labels, " > ")
	}
	if full == "" {
		return
	}
	m.lastCopied = full
	w := m.clipOut
	if w == nil {
		w = os.Stdout
	}
	if err := writeOSC52Clipboard(w, full); err != nil {
		m.copyNotice = m.txt("复制失败: ", "copy failed: ") + err.Error()
		return
	}
	m.copyNotice = m.txt(fmt.Sprintf("已复制完整路径 (%d 字符)", len([]rune(full))), fmt.Sprintf("copied full path (%d chars)", len([]rune(full))))
}

func (m *Model) updateKey(key tea.KeyMsg) tea.Cmd {
	name := key.String()
	m.copyNotice = ""
	switch name {
	case "p":
		m.copySelectedPath()
		return nil
	case "l":
		if m.lang == langEN {
			m.lang = langZH
		} else {
			m.lang = langEN
		}
		m.copyNotice = m.txt("已切换为中文", "Language: English")
		return nil
	case "esc":
		// Esc clears an active search first; only quits when nothing is being searched.
		if m.lastSearch != "" || m.query != "" {
			m.clearSearch()
			return nil
		}
		m.quitting = true
		return tea.Quit
	case "q", "ctrl+c":
		m.quitting = true
		return tea.Quit
	case "v":
		m.cycleView()
		return nil
	case "r":
		m.view = viewGraph
		m.focusOn(m.tree.root())
		return nil
	}
	if ok, cmd := m.updateTimelineKey(name); ok {
		return cmd
	}
	if m.navigate(name) {
		return nil
	}
	if m.view == viewTopTable {
		switch name {
		case "enter":
			m.view = viewFrames
			m.lastSearch = m.topTable.rows[m.topTable.cursor].name
			m.exactSearch = true
			m.focusOn(m.tree.root())
			m.selectFirstMatch()
		case "s":
			m.topTable.sortByTotal = !m.topTable.sortByTotal
			m.topTable.sortRows()
		}
		return nil
	}

	switch name {
	case "right":
		m.moveHorizontal(1)
	case "left", "h":
		m.moveHorizontal(-1)
	case "enter":
		m.zoomIn()
	case "backspace":
		m.zoomOut()
	case "/":
		m.searching = true
		m.query = ""
	case "n":
		m.nextMatch(1)
	case "N":
		m.nextMatch(-1)
	}
	return nil
}

// AttachTimeline enables the interactive timeline bar on this viewer model.
func (m *Model) AttachTimeline(tl *Timeline) {
	if tl == nil || len(tl.Samples) == 0 {
		return
	}
	m.ctx = context.Background()
	m.tl = tl
	m.tlCPUFilter = -1
	m.tlGear = 1 // Default to coarse step (T/50); 2 = standard (T/200), 3 = fine (10ms)
	m.tlBuckets = 800
	m.tlLo, m.tlHi = 0, m.tlBuckets-1
	m.tlCols = tl.BucketTotals(m.tlBuckets)
	m.baseSummary = m.summary
	m.applyTimelineWindow()
}

// SetColorScheme sets the flamegraph color scheme (fire or grafana).
func (m *Model) SetColorScheme(cs ColorScheme) {
	m.colorScheme = cs
}

// TLActive reports whether a timeline is attached.
func (m *Model) TLActive() bool { return m.tl != nil && len(m.tl.Samples) > 0 }

func (m *Model) tlWindowNanoseconds() (int64, int64) {
	if !m.TLActive() {
		return 0, 0
	}
	span := m.tl.span()
	n0 := m.tl.T0 + span*int64(m.tlLo)/int64(m.tlBuckets)
	n1 := m.tl.T0 + span*int64(m.tlHi+1)/int64(m.tlBuckets)
	return n0, n1
}

func (m *Model) applyTimelineWindow() {
	if !m.TLActive() {
		return
	}
	m.tlLo = max(0, min(m.tlLo, m.tlBuckets-1))
	m.tlHi = max(m.tlLo, min(m.tlHi, m.tlBuckets-1))

	var cpus map[int]bool
	if m.tlCPUFilter >= 0 {
		cpus = map[int]bool{m.tlCPUFilter: true}
	}
	entries := m.tl.WindowEntries(m.tlLo, m.tlHi, m.tlBuckets, cpus)
	if len(entries) == 0 {
		// Keep the previous tree when a selected window happens to have zero samples.
		m.summary = "  window=EMPTY (no samples in selected range)"
		m.tlRangeSamples = 0
		return
	}

	tree := NewStackTree(context.Background())
	for stackText, weight := range entries {
		frames := strings.Split(stackText, ";")
		cleaned := make([]string, 0, len(frames))
		for _, f := range frames {
			f = strings.TrimSpace(f)
			if f != "" {
				cleaned = append(cleaned, f)
			}
		}
		if len(cleaned) > 0 {
			_ = tree.Add(cleaned, weight)
		}
	}
	newM, err := tree.BuildProfileModel("samples", m.baseSummary)
	if err != nil || newM == nil {
		return
	}
	// Preserve view mode, search, zoom-by-label and selected frame across window updates
	// so CPU / time-window / step changes update value/self/focus for the selected node.
	curView := m.view
	lastSearch, exact := m.lastSearch, m.exactSearch
	prevSelPath := m.selectedFrameLabels()
	prevTopName := ""
	if m.topTable != nil && m.view == viewTopTable && m.topTable.cursor >= 0 && m.topTable.cursor < len(m.topTable.rows) {
		prevTopName = m.topTable.rows[m.topTable.cursor].name
	}
	ttSortTotal := false
	if m.topTable != nil {
		ttSortTotal = m.topTable.sortByTotal
	}

	m.tree = newM.tree
	m.topTable = newM.topTable
	newM.colorScheme = m.colorScheme
	if m.topTable != nil {
		m.topTable.sortByTotal = ttSortTotal
		m.topTable.sortRows()
		m.restoreTopCursor(prevTopName)
	}
	m.view = curView
	m.lastSearch = lastSearch
	m.exactSearch = exact
	m.focusOn(m.tree.root())
	if m.lastSearch != "" {
		m.selectFirstMatch()
	}
	if len(prevSelPath) > 0 {
		m.restoreSelectedByLabels(prevSelPath)
	}

	n0, n1 := m.tlWindowNanoseconds()
	tStart := time.Unix(0, n0).Format("15:04:05.000")
	tEnd := time.Unix(0, n1).Format("15:04:05.000")
	var total int64
	for _, v := range entries {
		total += v
	}
	cpuStr := "all CPUs"
	if m.tlCPUFilter >= 0 {
		cpuStr = fmt.Sprintf("CPU %d", m.tlCPUFilter)
	}
	m.summary = fmt.Sprintf("  %s..%s (%.2fs) %s  samples=%d", tStart, tEnd, float64(n1-n0)/1e9, cpuStr, total)
	m.tlRangeSamples = total
}

func (m *Model) updateTimelineKey(name string) (bool, tea.Cmd) {
	if !m.TLActive() {
		return false, nil
	}
	switch name {
	case "1", "2", "3":
		gear := int(name[0] - '0')
		m.setTLGear(gear)
		return true, nil
	case "0":
		m.tlLo, m.tlHi = 0, m.tlBuckets-1
		m.tlCPUFilter = -1
		m.applyTimelineWindow()
		return true, nil
	case "tab":
		m.tlAnchorLeft = !m.tlAnchorLeft
		return true, nil
	case "[", ",":
		m.moveTLEdge(-1)
	case "]", ".":
		m.moveTLEdge(1)
	case "{", "<", "shift+[":
		m.shiftTL(-1)
	case "}", ">", "shift+]":
		m.shiftTL(1)
	case "+", "=":
		st := m.tlStepBuckets()
		m.tlLo = max(0, m.tlLo-st)
		m.tlHi = min(m.tlBuckets-1, m.tlHi+st)
	case "-":
		st := m.tlStepBuckets()
		if m.tlHi-m.tlLo >= st {
			m.tlLo += st
			m.tlHi -= st
		}
	case "c":
		if m.tlCPUFilter < 0 {
			cpus := m.tl.CPUs()
			if len(cpus) > 0 {
				m.tlCPUFilter = cpus[0]
			}
		} else {
			cpus := m.tl.CPUs()
			nextIdx := -1
			for i, c := range cpus {
				if c == m.tlCPUFilter {
					nextIdx = i + 1
					break
				}
			}
			if nextIdx >= 0 && nextIdx < len(cpus) {
				m.tlCPUFilter = cpus[nextIdx]
			} else {
				m.tlCPUFilter = -1
			}
		}
		m.applyTimelineWindow()
		return true, nil
	default:
		return false, nil
	}
	m.applyTimelineWindow()
	return true, nil
}

func (m *Model) tlStepBuckets() int {
	switch m.tlGear {
	case 1:
		// Coarse: total span / 50 (16 buckets out of 800)
		st := m.tlBuckets / 50
		if st < 1 {
			st = 1
		}
		return st
	case 3:
		// Fine: 10ms window in buckets (minimum 1 bucket)
		stepNs := int64(10 * 1000 * 1000)
		st := int(int64(m.tlBuckets) * stepNs / m.tl.span())
		if st < 1 {
			st = 1
		}
		return st
	default:
		// Standard: span / 200 (4 buckets out of 800)
		st := m.tlBuckets / 200
		if st < 1 {
			st = 1
		}
		return st
	}
}

func (m *Model) setTLGear(gear int) {
	if gear < 1 || gear > 3 {
		return
	}
	m.tlGear = gear
	// tlBuckets stays fixed at 800 so the time selection window never jumps.
	// Refresh histogram cache for the fixed bucket count.
	if m.tl != nil {
		m.tlCols = m.tl.BucketTotals(m.tlBuckets)
		m.applyTimelineWindow()
	}
}

func (m *Model) moveTLEdge(delta int) {
	step := m.tlStepBuckets() * delta
	if m.tlAnchorLeft {
		m.tlLo = max(0, min(m.tlHi, m.tlLo+step))
	} else {
		m.tlHi = max(m.tlLo, min(m.tlBuckets-1, m.tlHi+step))
	}
}

func (m *Model) shiftTL(delta int) {
	step := m.tlStepBuckets() * delta
	width := m.tlHi - m.tlLo
	nlo := m.tlLo + step
	if nlo < 0 {
		nlo = 0
	}
	if nlo+width >= m.tlBuckets {
		nlo = m.tlBuckets - 1 - width
	}
	if nlo < 0 {
		nlo = 0
	}
	m.tlLo = nlo
	m.tlHi = nlo + width
}

func (m *Model) cycleView() {
	switch m.view {
	case viewGraph:
		m.view = viewFrames
	case viewFrames:
		m.view = viewGraph
		if m.topTable != nil {
			m.view = viewTopTable
		}
	case viewTopTable:
		m.view = viewGraph
	}
}

func (m *Model) navigate(key string) bool {
	if m.view == viewGraph {
		switch key {
		case "up", "k":
			m.moveVertical(-1)
			return true
		case "down", "j":
			m.moveVertical(1)
			return true
		}
	}

	cursor, count, page := &m.cursor, len(m.visible), m.viewportHeight()
	if m.view == viewTopTable {
		cursor, count, page = &m.topTable.cursor, len(m.topTable.rows), m.topTableHeight()
	}
	switch key {
	case "up", "k":
		*cursor--
	case "down", "j":
		*cursor++
	case "pgup":
		*cursor -= page
	case "pgdown":
		*cursor += page
	case "home":
		*cursor = 0
	case "end":
		*cursor = count - 1
	default:
		return false
	}

	*cursor = max(0, min(*cursor, count-1))
	if m.view != viewTopTable {
		m.ensureCursorVisible()
	}
	return true
}

func (m *Model) moveVertical(delta int) {
	if m.cursor < 0 || m.cursor >= len(m.visible) {
		return
	}

	selected := m.visible[m.cursor]
	switch {
	case delta > 0 && len(selected.Children) > 0:
		// The first child immediately follows its parent in preorder.
		m.cursor++
	case delta > 0:
		m.cursor = 0
	default:
		for index := m.cursor - 1; index >= 0; index-- {
			if m.visible[index] == selected.Parent {
				m.cursor = index
				break
			}
		}
	}
	m.ensureCursorVisible()
}

func (m *Model) moveHorizontal(delta int) {
	focus := m.visible.root()
	selected := m.selectedNode()
	if selected == nil || selected == focus {
		return
	}

	// The visible list is depth-first; skip nodes at other depths.
	for index := m.cursor + delta; index >= 0 && index < len(m.visible); index += delta {
		if m.visible[index].Level == selected.Level {
			m.cursor = index
			m.ensureCursorVisible()
			return
		}
	}
}

func (m *Model) zoomIn() {
	selected := m.selectedNode()
	if selected == nil || len(selected.Children) == 0 {
		return
	}
	if selected != m.visible.root() {
		// A subtree occupies a contiguous range of the preorder list.
		end := m.cursor + 1
		for end < len(m.visible) && m.visible[end].Level > selected.Level {
			end++
		}
		m.visible = m.visible[m.cursor:end:end]
	}
	m.cursor, m.offset = 0, 0
	m.refreshMatches()
}

func (m *Model) zoomOut() {
	previous := m.visible.root()
	if previous == nil || previous.Parent == nil {
		return
	}
	m.refreshVisible(previous.Parent)
	if index := slices.Index(m.visible, previous); index >= 0 {
		m.cursor = index
	}
	m.ensureCursorVisible()
}

func (m *Model) updateSearch(key tea.KeyMsg) {
	switch key.String() {
	case "ctrl+c", "esc":
		m.searching = false
		m.query = ""
		m.clearSearch()
		return
	case "enter", "ctrl+j":
		m.searching = false
		m.applySearch()
		return
	case "backspace":
		if len(m.query) > 0 {
			_, size := utf8.DecodeLastRuneInString(m.query)
			m.query = m.query[:len(m.query)-size]
		}
	case "space":
		m.query += " "
	default:
		if len(key.Runes) > 0 {
			m.query += string(key.Runes)
		}
	}
	// Live preview while typing so the user immediately sees query, highlight and match count.
	m.liveSearch()
}

func (m *Model) clearSearch() {
	m.query = ""
	m.lastSearch = ""
	m.exactSearch = false
	m.matches = map[*Node]bool{}
}

func (m *Model) liveSearch() {
	m.exactSearch = false
	m.lastSearch = strings.TrimSpace(m.query)
	m.selectFirstMatch()
}

func (m *Model) applySearch() {
	m.lastSearch = strings.TrimSpace(m.query)
	m.exactSearch = false
	m.selectFirstMatch()
}

func (m *Model) selectFirstMatch() {
	firstMatch := m.refreshMatches()
	if firstMatch >= 0 {
		m.cursor = firstMatch
		m.ensureCursorVisible()
	}
}

func (m *Model) refreshMatches() int {
	m.matches = map[*Node]bool{}
	if m.lastSearch == "" {
		return -1
	}
	needle := strings.ToLower(m.lastSearch)
	firstMatch := -1
	groupDepth := int64(0)
	for index, node := range m.visible {
		if m.exactSearch && !node.isFunction(groupDepth) {
			continue
		}
		if (m.exactSearch && node.Label == m.lastSearch) ||
			(!m.exactSearch && strings.Contains(strings.ToLower(node.Label), needle)) {
			m.matches[node] = true
			if firstMatch == -1 {
				firstMatch = index
			}
		}
	}
	return firstMatch
}

func (m *Model) nextMatch(dir int) {
	if len(m.matches) == 0 || len(m.visible) == 0 {
		return
	}
	for step := 1; step <= len(m.visible); step++ {
		index := ((m.cursor+dir*step)%len(m.visible) + len(m.visible)) % len(m.visible)
		if m.matches[m.visible[index]] {
			m.cursor = index
			m.ensureCursorVisible()
			return
		}
	}
}

// selectedFrameLabels returns labels from root to the currently selected node.
func (m *Model) selectedFrameLabels() []string {
	if m.view == viewTopTable {
		return nil
	}
	n := m.selectedNode()
	if n == nil {
		return nil
	}
	var out []string
	for cur := n; cur != nil; cur = cur.Parent {
		out = append(out, cur.Label)
	}
	slices.Reverse(out)
	return out
}

func (m *Model) restoreSelectedByLabels(labels []string) {
	cur := m.tree.root()
	if cur == nil || len(labels) == 0 || cur.Label != labels[0] {
		return
	}
	depth := 0
	for depth+1 < len(labels) {
		lbl := labels[depth+1]
		var next *Node
		for _, ch := range cur.Children {
			if ch.Label == lbl {
				next = ch
				break
			}
		}
		if next == nil {
			// Selected frame has no samples in this window/CPU filter: keep it selected via
			// zero-value chain nodes attached right after its deepest existing ancestor in preorder
			// so cursor position and keyboard navigation stay consistent.
			m.insertPlaceholderChain(cur, labels[depth+1:])
			return
		}
		cur = next
		depth++
	}
	for i, n := range m.visible {
		if n == cur {
			m.cursor = i
			m.ensureCursorVisible()
			return
		}
	}
}

func (m *Model) insertPlaceholderChain(parent *Node, labels []string) {
	if parent == nil || len(labels) == 0 {
		return
	}
	chain := make([]*Node, 0, len(labels))
	cur := parent
	for _, lbl := range labels {
		n := &Node{Label: lbl, Level: cur.Level + 1, Parent: cur}
		cur.Children = append(cur.Children, n)
		chain = append(chain, n)
		cur = n
	}
	// Find parent's index in m.visible and splice chain immediately after it (preorder).
	idx := slices.Index(m.visible, parent)
	if idx < 0 {
		return
	}
	updated := make([]*Node, 0, len(m.visible)+len(chain))
	updated = append(updated, m.visible[:idx+1]...)
	updated = append(updated, chain...)
	updated = append(updated, m.visible[idx+1:]...)
	m.visible = updated
	m.cursor = idx + len(chain)
	m.ensureCursorVisible()
}

func (m *Model) restoreTopCursor(name string) {
	if m.topTable == nil || name == "" {
		return
	}
	for i, r := range m.topTable.rows {
		if r.name == name {
			m.topTable.cursor = i
			return
		}
	}
}

func (m *Model) focusOn(node *Node) {
	m.cursor = 0
	m.offset = 0
	m.refreshVisible(node)
}

func (m *Model) refreshVisible(root *Node) {
	m.visible = m.tree
	if root != m.tree.root() {
		m.visible = slices.Collect(walkPreorder(root))
	}
	m.refreshMatches()
	m.clampCursor()
}

func walkPreorder(root *Node) iter.Seq[*Node] {
	return func(yield func(*Node) bool) {
		if root == nil {
			return
		}

		pending := []*Node{root}
		for len(pending) > 0 {
			last := len(pending) - 1
			node := pending[last]
			pending = pending[:last]
			if !yield(node) {
				return
			}

			for _, child := range slices.Backward(node.Children) {
				pending = append(pending, child)
			}
		}
	}
}

func (m *Model) selectedNode() *Node {
	if len(m.visible) == 0 || m.cursor < 0 || m.cursor >= len(m.visible) {
		return m.visible.root()
	}
	return m.visible[m.cursor]
}

func (m *Model) clampCursor() {
	m.cursor = max(0, min(m.cursor, len(m.visible)-1))
	m.ensureCursorVisible()
}

func (m *Model) ensureCursorVisible() {
	depth := 0
	if selected := m.selectedNode(); selected != nil {
		depth = int(selected.Level - m.visible.root().Level)
	}
	viewport := max(m.viewportHeight(), 1)
	minOffset := max(0, depth-viewport+1)
	m.offset = max(minOffset, min(m.offset, depth))
}
