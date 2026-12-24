package tui

import (
	"io"
	"sync"

	"github.com/charmbracelet/x/ansi"
)

var clipMu sync.Mutex

// writeOSC52Clipboard writes OSC 52 for both system clipboard (Ctrl+V) and primary selection.
// OSC 52 does not move the cursor or print glyphs, so writing it between screen flushes is safe.
func writeOSC52Clipboard(w io.Writer, text string) error {
	clipMu.Lock()
	defer clipMu.Unlock()
	_, err := io.WriteString(w, ansi.SetSystemClipboard(text)+ansi.SetPrimaryClipboard(text))
	return err
}
