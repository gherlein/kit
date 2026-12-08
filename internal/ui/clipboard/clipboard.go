package clipboard

import (
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
)

// ClipboardResultMsg is emitted after CopyToClipboard finishes attempting
// the native clipboard write. Err is nil on success. Consumers (AppModel)
// surface Err as a visible system message so a silent OSC-52 failure +
// missing xclip/wl-copy doesn't leave the user wondering why /copy-last
// produced no effect. This was issue #8's follow-on: the previous code
// swallowed atotto's error, so a broken clipboard looked identical to a
// working one.
type ClipboardResultMsg struct {
	// Size is the number of bytes that were attempted.
	Size int
	// Err is non-nil when the native clipboard path (atotto) failed.
	// OSC 52 has no reliable error channel, so a nil Err does not prove
	// the clipboard actually received the text — only that atotto didn't
	// report a failure.
	Err error
}

// CopyToClipboard writes text to both the system clipboard and via OSC 52.
// Returns a tea.Cmd that can be used in Bubble Tea's Update flow.
// The returned command emits a ClipboardResultMsg when the native write
// completes so callers can surface failures to the user.
func CopyToClipboard(text string) tea.Cmd {
	if text == "" {
		return nil
	}

	return tea.Sequence(
		// Method 1: OSC 52 escape sequence (works in modern terminals).
		// No error channel is available; we assume the terminal honors
		// it when OSC 52 is enabled and silently drops it otherwise.
		tea.SetClipboard(text),

		// Method 2: Native system clipboard (atotto/clipboard). Any
		// error is surfaced via ClipboardResultMsg so the TUI can
		// render a visible system message.
		func() tea.Msg {
			err := clipboard.WriteAll(text)
			return ClipboardResultMsg{Size: len(text), Err: err}
		},
	)
}
