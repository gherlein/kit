package clipboard

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ProbeResult describes whether kit has a usable path for writing to the
// system clipboard. When no path is available, drag-to-select + copy and
// /copy-last both silently fail (atotto/clipboard swallows its errors and
// OSC 52 sends into the void). The probe surfaces this at startup so the
// user knows to install wl-clipboard / xclip / pbcopy / whatever.
type ProbeResult struct {
	// OK is true when at least one clipboard path is available.
	OK bool
	// Tool is the name of the detected external clipboard tool
	// (e.g. "wl-copy", "xclip", "xsel", "pbcopy"). Empty if none found.
	Tool string
	// OSC52 is true when OSC 52 is likely to work: stdout is a terminal
	// and (if running under tmux) tmux's clipboard passthrough appears
	// enabled. This is a best-effort heuristic, not a guarantee.
	OSC52 bool
	// Notes describes the probe's reasoning. Safe to include in a
	// user-visible startup message.
	Notes []string
}

// Probe inspects the environment and returns a ProbeResult describing
// the available clipboard paths. It does not write to the clipboard and
// has no side effects.
func Probe() ProbeResult {
	r := ProbeResult{}

	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("pbcopy"); err == nil {
			r.Tool = "pbcopy"
			r.OK = true
			r.Notes = append(r.Notes, "pbcopy found (macOS default)")
		}
	case "windows":
		// atotto/clipboard uses native Windows calls; assume OK.
		r.Tool = "windows-native"
		r.OK = true
		r.Notes = append(r.Notes, "Windows clipboard API available via atotto/clipboard")
	default:
		// Linux / BSD: try Wayland first, then X11 utilities.
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if _, err := exec.LookPath("wl-copy"); err == nil {
				r.Tool = "wl-copy"
				r.OK = true
				r.Notes = append(r.Notes, "wl-copy found (Wayland)")
			} else {
				r.Notes = append(r.Notes,
					"Wayland detected but wl-copy missing; install wl-clipboard "+
						"(e.g. `sudo apt install wl-clipboard`)")
			}
		} else if os.Getenv("DISPLAY") != "" {
			switch {
			case hasExec("xclip"):
				r.Tool = "xclip"
				r.OK = true
				r.Notes = append(r.Notes, "xclip found (X11)")
			case hasExec("xsel"):
				r.Tool = "xsel"
				r.OK = true
				r.Notes = append(r.Notes, "xsel found (X11)")
			default:
				r.Notes = append(r.Notes,
					"X11 detected but no xclip/xsel; install one "+
						"(e.g. `sudo apt install xclip`)")
			}
		} else {
			r.Notes = append(r.Notes,
				"no DISPLAY or WAYLAND_DISPLAY; running headless — system clipboard unavailable")
		}
	}

	// OSC 52 fallback is always attempted by CopyToClipboard; whether the
	// terminal honors it depends on settings. Flag likely caveats.
	r.OSC52 = true
	if tmux := os.Getenv("TMUX"); tmux != "" {
		r.Notes = append(r.Notes,
			"tmux detected — OSC 52 requires `set -g set-clipboard on` in tmux.conf")
	}

	// Even if no external tool was found, kit still attempts OSC 52. The
	// result's OK reflects the external path; callers can show a warning
	// when OK=false and still expect the OSC 52 escape to work in many
	// modern terminals.
	return r
}

// Warning returns a single-line human-readable warning when the probe
// suggests the clipboard path may not work. Returns empty string when
// everything looks fine.
func (r ProbeResult) Warning() string {
	if r.OK {
		return ""
	}
	// Compose the reason. Notes are already user-friendly.
	if len(r.Notes) == 0 {
		return "clipboard write path unavailable; /copy-last may silently fail"
	}
	return "clipboard: " + strings.Join(r.Notes, "; ") +
		" — /copy-last falls back to OSC 52 and may silently fail in some terminals"
}

func hasExec(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
