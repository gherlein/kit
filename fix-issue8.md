# fix-issue8 — TUI selection/copy issues

## 1. Why native selection/copy doesn't work

`kit` runs its TUI under Bubble Tea v2 with two settings that together suppress
the terminal's own selection engine (`internal/ui/model.go:2485-2491`):

```go
v := tea.NewView(finalContent)
v.AltScreen  = true
v.MouseMode  = tea.MouseModeCellMotion
v.ReportFocus = true
v.KeyboardEnhancements = tea.KeyboardEnhancements{ReportEventTypes: true}
```

The overlay path (`model.go:2362-2372`) and the ollama progress screen
(`internal/ui/progress/ollama.go:122-123`) set the same pair.

- **Alt-screen buffer.** The UI renders into the terminal's alternate screen,
  so even if you could select, the host terminal keeps no real scrollback for
  it — drag is limited to what's on screen right now.
- **Cell-motion mouse tracking.** Every click/drag/release is delivered to the
  app as `tea.MouseClickMsg / MouseMotionMsg / MouseReleaseMsg`, so the
  terminal never sees those events and never does native click-drag-to-select.

### The app's replacement selection only partly works

`model.go:1231-1263` routes mouse events **only** to `m.scrollList` — the
message viewport. That means:

1. **The input prompt (the red-bordered box) is unselectable.** `InputComponent`
   isn't wired to receive `MouseClickMsg` / `MouseMotionMsg`.
2. **Selection in the scrollback is drag-then-release-only.** On
   `MouseReleaseMsg` the code copies immediately and *clears* the selection
   (`model.go:1252-1263`). The next keypress also wipes it
   (`model.go:1268-1271`). There is no "highlight, then press copy key" flow.
3. **Copy can silently no-op.** `internal/ui/clipboard/clipboard.go` tries OSC
   52 via `tea.SetClipboard` + `atotto/clipboard.WriteAll`, with the atotto
   error discarded. OSC 52 is often disabled by default (GNOME Terminal,
   older tmux); `atotto` shells out to `xclip` / `wl-copy` / `pbcopy` and fails
   silently if none is installed.
4. Anything in alt-screen is also gone as soon as it scrolls out — there's no
   real terminal scrollback.

### Practical workaround right now

Most terminal emulators let you **hold Shift while click-dragging** to bypass
mouse tracking and do a native selection. That handles the prompt box too, but
still only for what's currently on-screen (alt-screen = no upward scrollback
in the host terminal).

### Why the tool-call error couldn't be grabbed

The error line was in the scrollback viewport (selectable via the in-app
drag), but:

- if you tried Shift-drag you got only the visible portion,
- if you tried plain drag, `MouseReleaseMsg` copy succeeded into nothing
  (no clipboard tool / OSC 52 not whitelisted), and
- any subsequent keypress wiped the highlight before you could react.

---

## 2. Recommended fixes, in implementation order

Ordered by **user impact per line of code**. (1) and (2) remove the immediate
pain without restructuring anything; (3) and (4) improve the existing
selection flow; (5) is a bigger architectural lever to hold in reserve.

### (1) Add `/copy-last` — highest ROI, fully self-contained

A slash command (plus an optional keybind) that copies the raw text of the
most recent non-user scrollback item to the clipboard. This makes the
"capture a tool error" workflow trivial: after the error appears, type
`/copy-last` and paste it anywhere. No mouse, no selection, no alt-screen
gotchas.

#### Design

Scrollback items carry raw content already:

- `TextMessageItem.content` holds the raw string
  (`internal/ui/message_items.go:20-26`).
- Roles in use: `"user"`, `"assistant"`, `"tool"`, `"error"`, `"system"`,
  `"extension"` (grep of `NewStyledMessageItem`).

We need:

1. A way to read raw content off a `MessageItem` without knowing its concrete
   type.
2. A slash command that scans backwards through `m.messages` and copies the
   first item matching a role filter.
3. (Optional) a leader-chord keybind so it works without leaving the
   keyboard.

#### Step-by-step implementation

**Step 1 — expose raw content on `MessageItem`.**

In `internal/ui/scrolllist.go` extend the existing interface (the only field
we need is the raw string, not the pre-rendered one):

```go
// MessageItem is the interface all scrollback messages must implement.
type MessageItem interface {
    Render(width int) string
    Height() int
    ID() string
    // Role returns a tag used for filtering ("assistant", "tool", "error", …).
    Role() string
    // Raw returns unstyled text suitable for copying to the clipboard.
    Raw() string
}
```

Implement on each concrete type. For `TextMessageItem`
(`internal/ui/message_items.go`):

```go
func (m *TextMessageItem) Role() string { return m.role }
func (m *TextMessageItem) Raw() string  { return m.content }
```

For `StreamingMessageItem` return `s.role` and `s.content`. For
`SystemMessageItem` return `"system"` and its raw content. For any
non-text items (spinners, progress bars) return `""` from `Raw()` — those
are filtered out.

Fallback path: if exposing on the interface is too invasive, add a
side-channel type assertion and only support the types that implement a new
`rawContenter` interface. Interface-extension is cleaner and the types are
few.

**Step 2 — register the command** in
`internal/ui/commands/commands.go`:

```go
{
    Name:        "/copy-last",
    Description: "Copy the last assistant / tool / error message to the clipboard",
    Category:    "System",
    Aliases:     []string{"/cl", "/yy"},
},
```

**Step 3 — dispatch it** in `handleSlashCommand`
(`internal/ui/model.go:2966-2968`):

```go
case "/copy-last":
    return m.handleCopyLastCommand(args)
```

**Step 4 — implement the handler.** Put it near the other handlers in
`model.go`:

```go
// handleCopyLastCommand copies the raw content of the most recent scrollback
// item matching args (default: last non-user item). args may be:
//   ""            → last of: assistant, tool, error, extension, system
//   "assistant"   → last assistant message
//   "tool"        → last tool call/result
//   "error"       → last error
//   "user"        → last user message
//   "all"         → entire scrollback joined with blank lines
func (m *AppModel) handleCopyLastCommand(args string) tea.Cmd {
    filter := strings.TrimSpace(strings.ToLower(args))

    // "all" dumps the whole transcript.
    if filter == "all" {
        var buf strings.Builder
        for _, it := range m.messages {
            if r := it.Raw(); r != "" {
                buf.WriteString(r)
                buf.WriteString("\n\n")
            }
        }
        text := strings.TrimRight(buf.String(), "\n")
        if text == "" {
            m.printSystemMessage("Nothing to copy.")
            return nil
        }
        m.printSystemMessage(fmt.Sprintf("Copied %d bytes to clipboard.", len(text)))
        return clipboard.CopyToClipboard(text)
    }

    // Default: first non-user item; otherwise the named role.
    match := func(role string) bool {
        if filter == "" {
            return role != "user"
        }
        return role == filter
    }

    for i := len(m.messages) - 1; i >= 0; i-- {
        it := m.messages[i]
        if !match(it.Role()) {
            continue
        }
        text := strings.TrimSpace(it.Raw())
        if text == "" {
            continue
        }
        m.printSystemMessage(
            fmt.Sprintf("Copied last %s message (%d bytes) to clipboard.",
                it.Role(), len(text)))
        return clipboard.CopyToClipboard(text)
    }

    m.printSystemMessage("No matching message to copy.")
    return nil
}
```

Notes:

- `clipboard.CopyToClipboard` already does both OSC 52 and the native path
  (`internal/ui/clipboard/clipboard.go`). Step (4) of this document
  improves its error reporting — once that's in, this handler will surface
  real failures instead of silently succeeding.
- `printSystemMessage` gives the user visible confirmation; this is
  important because the clipboard write itself is asynchronous and can
  silently fail today.

**Step 5 — optional leader chord.** The app already has a `Ctrl+X`
leader-chord handler (`model.go:1372-1376`). Add a branch so `Ctrl+X y`
invokes the same handler without needing to type a slash command:

```go
case "y":
    return m.handleCopyLastCommand("")
```

Update the `/help` output and any key-reference widget (the hint line printed
by `InputComponent`) to mention it.

**Step 6 — tests.** In `internal/ui/model_test.go` assemble a `ScrollList`
with a few `StyledMessageItem`s of varying roles, call `handleCopyLastCommand`
with each filter, and assert:

- the correct `tea.Cmd` is returned (not nil),
- the system message added to `m.messages` names the expected role,
- `"user"` and `"all"` filters work,
- empty-scrollback prints "Nothing to copy." and returns nil.

No network, no real clipboard — the `tea.Cmd` is opaque; assert on the
observable side effects.

#### Why this is first

- No architectural change. One new interface method, one new command, one
  handler, one optional keybind.
- Works regardless of terminal mouse support, tmux OSC 52 settings, or
  Wayland / X11 clipboard-tool availability — because it runs inside the
  existing `CopyToClipboard` path which already tries both OSC 52 and the
  native tool. If the clipboard machinery is broken, fix (4) surfaces that
  immediately.
- Solves 90 % of the "I need to paste this error into a ticket" case.

---

### (2) Don't auto-clear the selection; add an explicit copy keybind

Second-biggest UX win. Today the selection workflow is: drag, release, the
text is copied and the highlight instantly disappears. If the copy silently
failed (see (4)) you have no second chance — and any subsequent keypress
clears the selection regardless (`model.go:1268-1271`).

#### Changes

- **Don't copy on `MouseReleaseMsg`.** Remove the `CopyToClipboard` call in
  `model.go:1252-1263`. Leave the selection intact.
- **Don't clear on every keypress.** In the `tea.KeyPressMsg` branch
  (`model.go:1267-1271`) only clear the selection on *printable* keys or on
  `Esc` — not on modifiers, function keys, or arrow keys. Better: require a
  typed character to clear it (use `len(msg.Runes) > 0 && !msg.Alt && !msg.Ctrl`).
- **Add explicit copy keys.** In the same key-press block:

  ```go
  case "ctrl+shift+c", "y":
      if m.scrollList.HasSelection() {
          text := m.scrollList.ExtractSelectedText()
          m.scrollList.ClearSelection()
          if text != "" {
              return m, clipboard.CopyToClipboard(text)
          }
      }
  ```

  `"y"` is vim-style and only fires when a selection is active, so it
  doesn't conflict with typing in the prompt (the prompt textarea consumes
  keypresses first). `ctrl+shift+c` is the conventional terminal copy
  binding.
- **Add `Esc` to cancel selection** without copying.

#### Why second

It keeps mouse selection viable for users who prefer it, and works together
with (4) so the user sees failures.

---

### (3) Route mouse events to the input component (selectable prompt)

The prompt box — the red-bordered one in the screenshot — is rendered by
`InputComponent` (via `m.input.View()` in `renderInput`). It receives
`tea.KeyPressMsg` from the parent but not `tea.MouseClickMsg` /
`tea.MouseMotionMsg` / `tea.MouseReleaseMsg`. The big mouse branches in
`model.go:1216-1264` all return without forwarding the message to `m.input`.

#### Options, cheapest first

**Option A — Shift-bypass as the documented answer (zero code).**

Most terminal emulators honor `Shift+drag` to suppress mouse-tracking and do
a native selection. Document it in the startup help line:

```
Enter your prompt (Type /help for commands, Ctrl+C to quit, Shift+drag to select)
```

This is the string in `InputComponent.hideHint` territory — grep for
`Type /help for commands` and extend it. Cheap, immediate, and applies to the
whole TUI.

**Option B — wire `InputComponent` into the selection system.**

Bigger: the existing `ScrollList` selection is tightly coupled to a list of
`MessageItem`s. The input textarea has its own cursor/selection model
(Bubbles `textarea`). The simplest path is to forward `MouseClickMsg` /
`MouseMotionMsg` / `MouseReleaseMsg` to the input component whenever the
click's `Y` is inside the input region, and let the textarea's own
`Update()` handle cursor placement and selection (Bubbles textarea supports
mouse-driven cursor moves).

Sketch in `model.go`'s mouse branches:

```go
if msg.Y >= m.inputYOffset && msg.Y < m.inputYOffset+m.inputHeight {
    updated, cmd := m.input.Update(msg)
    m.input, _ = updated.(inputComponentIface)
    cmds = append(cmds, cmd)
    return m, tea.Batch(cmds...)
}
```

You'll need `m.inputYOffset` / `m.inputHeight`; they exist as local values
in `distributeHeight`/`renderInput` — promote them to fields on `AppModel`.

Do (A) first; it's free. Do (B) only if users still complain.

---

### (4) Clipboard-health probe at startup

Today `clipboard.CopyToClipboard`:

```go
return tea.Sequence(
    tea.SetClipboard(text),          // OSC 52
    func() tea.Msg {                  // atotto — shells out
        _ = clipboard.WriteAll(text)
        return nil
    },
)
```

swallows the atotto error and has no way to know whether OSC 52 was honored.
Users see nothing when both paths fail.

#### Changes

- **Probe at startup** from `runInteractiveModeBubbleTea` (`cmd/root.go`
  around where `appInstance.SetProgram` is called). Detect the environment:
  - `WAYLAND_DISPLAY` set → look for `wl-copy` on `PATH`.
  - `DISPLAY` set → look for `xclip` or `xsel`.
  - `darwin` → `pbcopy` is always present; skip.
  - `TMUX` set → warn that OSC 52 requires
    `set -g set-clipboard on` in tmux.conf.
  - None of the above → warn.

  Print a one-line system message when something's missing, e.g.

  ```
  [kit] clipboard: wl-copy not found; Shift+drag selection will not copy.
         Install wl-clipboard (e.g. `sudo apt install wl-clipboard`).
  ```

- **Propagate the atotto error.** Change `CopyToClipboard` to return a
  `tea.Cmd` that emits a `ClipboardResultMsg{Err error}`, and have
  `AppModel` render a transient system message on failure. Keep the OSC 52
  path silent (there's no reliable error channel for it).

- **Optional**: cache the probe result on `AppModel` and skip the
  file-clipboard path entirely if no tool is available — fall back to
  writing the copied text to `$TMPDIR/kit-clipboard.txt` and telling the
  user where to find it. This doubles as a recovery path for tmux users
  with `set-clipboard off`.

This fix makes (1), (2), and (3) visibly trustworthy.

---

### (5) Optional inline (non-alt-screen) mode

The biggest lever, held for last because it's an architectural choice the
maintainers should make deliberately.

#### What it would do

Switch `v.AltScreen = true` to `false` (and drop `MouseModeCellMotion`
while we're at it). Bubble Tea's inline mode renders into the terminal's
*normal* buffer. Consequences:

- The host terminal gets real scrollback for everything kit has printed.
- Native selection works everywhere, including the prompt — no custom
  selection code needed.
- No mouse tracking, so Shift-drag isn't needed.
- You lose the "stacked layout where the prompt sits at the bottom" look.
  The rendered view scrolls up as new content arrives, which is how most
  REPLs feel (`bash`, `python`, `psql`) but unlike Claude Code / crush.
- You also lose the clean re-render model the TUI relies on: any in-place
  updates (streaming tokens, spinners, progress bars) have to be done with
  careful ANSI cursor moves instead of full-screen redraws. Bubble Tea v2
  supports this, but some components (tree selector, model selector,
  session selector — all of which currently set `v.AltScreen = true`) still
  need the alternate screen.

#### Implementation sketch

- Add a config flag `ui.inline = true/false` (default false to preserve
  current behavior).
- In `View()` (`internal/ui/model.go:2340`), gate `v.AltScreen` on the flag.
- When inline, skip the mouse registration: `v.MouseMode = tea.MouseModeNone`.
  This gives the terminal back its native selection.
- When entering any modal selector (tree/model/session/overlay), temporarily
  switch to alt-screen for that modal's View, and restore inline on exit.
  The selectors already set `v.AltScreen = true` individually, so this
  mostly works today — verify the transition with a manual test on GNOME
  Terminal, iTerm2, and tmux.
- The in-app selection handler (`scrolllist.go HandleMouseDown/Drag/Up`)
  becomes dead code in inline mode — leave it in place for users on
  alt-screen, gate the wiring in `model.go:1231-1264` on the flag.
- Document the trade-offs in the README: inline = better copy/paste, stacked
  = better live layout.

#### Why last

- Significant testing matrix (three OSes × several terminals × tmux/no-tmux).
- Some visual polish has to be rethought for the scroll-up flow.
- Fixes (1)–(4) solve the real user complaints without the churn.

---

## 3. Summary

| # | Fix                               | Effort | User-visible impact                              |
|---|------------------------------------|--------|--------------------------------------------------|
| 1 | `/copy-last` command + keybind     | Small  | Capturing tool errors becomes trivial.           |
| 2 | Preserve selection, explicit copy  | Small  | Mouse selection becomes reliable, not one-shot.  |
| 3 | Mouse into input + Shift-drag hint | Mixed  | Prompt text is finally selectable.               |
| 4 | Clipboard health probe + errors    | Small  | Silent failures become visible.                  |
| 5 | Inline (non-alt-screen) mode       | Large  | Native terminal selection and scrollback return. |

Do 1–2 next; 3 (option A) comes for free alongside them; 4 hardens the
whole chain; 5 is a future architectural bet.
