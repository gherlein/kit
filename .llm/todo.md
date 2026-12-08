# Autonomous build progress — fix-issue8 branch

Source specs:
- `fix-issue8.md` — UI copy/selection fixes.
- `agent-testing-plan.md` — agent robustness test plan + code changes.

## Delivered

### Production code
- `internal/ui/scrolllist.go` — MessageItem interface extended with
  `Role()` and `Raw()`.
- `internal/ui/message_items.go` — `Role()`/`Raw()` on all 4 concrete
  types.
- `internal/agent/tool_wrappers.go` — `recoverTool`, `timeoutTool`,
  `wrapToolsForRobustness`, `DefaultToolTimeout` (5 min).
- `internal/agent/agent.go` — `AgentConfig.ToolTimeout`,
  `DisableToolSafetyWrappers`; `NewAgent` and `rebuildFantasyAgent`
  apply the wrappers; struct carries `toolTimeout` and
  `disableSafetyWrappers`.
- `internal/ui/clipboard/probe.go` — `Probe()` + `ProbeResult` with
  platform detection (Wayland/X11/macOS/Windows/tmux).
- `internal/ui/commands/commands.go` — `/copy-last` slash command
  registered with aliases `/cl`, `/yy`, role-tab-completion.
- `internal/ui/model.go`:
  - `handleCopyLastCommand` with filter by role, `all`, empty-scrollback
    handling, byte-count reporting.
  - `Ctrl+X y` leader-chord keybind.
  - Mouse release no longer auto-copies; `ctrl+shift+c`/`y` copy,
    `esc` cancels. Selection preserved across non-printable keypresses.
  - `printSystemMessage` / `printToolResult` / `printErrorResponse` now
    pass raw text to `rawContent` so `Raw()` returns plain content.
  - Input hint mentions Shift+drag + `/copy-last`.
- `cmd/root.go` — probe runs at startup; warnings added to
  `startupExtensionMessages` so they appear in the TUI banner.

### Test code
- `internal/ui/scrolllist_role_raw_test.go` — 7 subtests covering
  every concrete `MessageItem`.
- `internal/ui/copy_last_test.go` — 8 tests covering the /copy-last
  filter semantics.
- `internal/ui/clipboard/probe_test.go` — 3 tests.
- `internal/agent/tool_wrappers_test.go` — 7 wrapper tests (panic
  recovery, timeout, parent-cancel propagation, zero-disable,
  combined).
- `internal/agent/failure_execution_test.go` — 6 Category B tests
  (B1/B2/B3/B4/B6 plus parent-cancel).
- `internal/agent/agent_wrappers_integration_test.go` — 2 integration
  smoke tests.
- `internal/agent/testfakes/misbehaving_tool.go` +
  `misbehaving_tool_test.go` — fixture with 9 Modes and 9 meta-tests.

### Docs
- `docs/DESIGN.md`, `docs/TEST-PLAN.md`.
- `.llm/todo.md` (this file).
- `.llm/reviews/deferred.md` — comprehensive deferral log.

## Verification

- `go test -race ./...` — all 20 packages pass.
- `go build ./cmd/kit` — 88 MB binary builds clean.
- `go vet ./cmd/... ./internal/... ./pkg/...` — clean.

## Deferred

See `.llm/reviews/deferred.md` for full rationale.

Summary:
- FakeLLM fixture (unblocks Category A, D end-to-end).
- FlakyMCPServer (unblocks Category C end-to-end).
- ScrollbackHarness (unblocks Category E end-to-end).
- Fuzzing and property tests (Phase P).
- fix-issue8.md fix (3) option B (mouse into input component) and
  fix (5) (inline mode).
- Session persistence failure tests (Category F).
- Pre-step context-budget check.
- Full watchdog with tool quarantining.

## Review gate

Running in parallel:
- Spec compliance → `.llm/reviews/spec-review.md`
- Design / architecture → `.llm/reviews/design-review.md`
- Security → `.llm/reviews/security-review.md`

## Remaining tasks

- Review remediation after all three reviews land.
- Final commit with `Co-Authored-By` per user CLAUDE.md convention
  (user must approve commit command first).
- Summary to user.
