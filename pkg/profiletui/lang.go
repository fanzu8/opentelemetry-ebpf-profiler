package tui

// TUI display language (toggled at runtime with the 'l' key).
const (
	langZH = 0
	langEN = 1
)

func (m *Model) isEN() bool { return m.lang == langEN }

func (m *Model) langName() string {
	if m.lang == langEN {
		return "English"
	}
	return "中文"
}

func (m *Model) txt(zh, en string) string {
	if m.lang == langEN {
		return en
	}
	return zh
}

func (m *Model) viewDisplayName() string {
	switch m.view {
	case viewFrames:
		return m.txt("列表", "list")
	case viewTopTable:
		return "Top"
	default:
		return m.txt("火焰图", "graph")
	}
}
