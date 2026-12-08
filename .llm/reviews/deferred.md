# Deferred work

Items from `fix-issue8.md` and `agent-testing-plan.md` not delivered on the
initial `fix-issue-8` branch, with rationale. Each is a candidate for a
follow-up branch.

## fix-issue8.md

### Fix (3) Option B — route mouse events into `InputComponent`

**Status:** Deferred. Fix (3) Option A (document Shift+drag in the input hint)
is done.

**Rationale:** Option B requires wiring `tea.MouseClickMsg` / `MouseMotionMsg`
/ `MouseReleaseMsg` into `InputComponent.Update` and giving `AppModel`
access to `m.inputYOffset`/`m.inputHeight` as live fields rather than
locals. The textarea in Bubbles supports mouse cursor positioning but
selection behavior needs its own investigation. Shift+drag covers most
terminals today and is zero-cost.

**Exit criterion for picking this up:** user report that Shift+drag
doesn't work in a meaningful terminal.

### Fix (5) — inline (non-alt-screen) mode

**Status:** Deferred, explicit non-goal for this branch.

**Rationale:** Large architectural change (cross-terminal testing matrix,
reworking in-place updates for streaming/spinners, interaction with the
tree/model/session/overlay selectors that each set `AltScreen=true`).
Fixes (1)-(4) resolve the immediate user pain.

## agent-testing-plan.md

### §4 Fixtures

- **FakeLLM:** Deferred. Implementing a scriptable
  `fantasy.LanguageModel` requires a concrete
  `Stream`/`Generate`/`GenerateObject`/`StreamObject` implementation
  including `StreamResponse` construction. Without it, Category A and
  Category D end-to-end tests (LLM emits unknown tool / infinite loop /
  length stop mid-tool) can't be driven.
  **Effort:** ~300 LOC plus thorough investigation of the fantasy
  `StreamResponse` type. Held until there's a specific test that
  needs it.

- **FlakyMCPServer:** Deferred. Would extend the in-process MCP pattern
  from `internal/tools/inprocess_test.go:14`. Without it, Category C
  rows C1–C6 are not exercised end-to-end.

- **ScrollbackHarness:** Deferred. The unit tests in
  `internal/ui/copy_last_test.go` and `scrolllist_role_raw_test.go`
  already assert on `Role()`/`Raw()`. A full harness would be needed
  for Category E end-to-end tests that emit events through the app
  event bus.

### §2 Failure matrix — unlanded rows

- **A1** unknown tool (covered at the fantasy level, `agent.go:713` /
  `1053`), no kit-side end-to-end test yet.
- **A2** disabled-via-extension: needs a live tool-wrapper vetoing the
  call end-to-end.
- **A3** schema validation fail: depends on fantasy's validator path;
  untested at kit level.
- **A5** malformed tool_use from provider: needs fantasy-internal path
  or a custom provider fake.
- **B5** block-forever watchdog: cannot force-kill a Go goroutine.
  `timeoutTool` returns quickly via the `select` on `done`/`ctx.Done()`
  — this does leak the inner goroutine until it checks context. Logged
  as a known limitation; a true watchdog would need tool authors to
  opt into cancellation.
- **C1–C6** MCP transport failures: need FlakyMCPServer.
- **D1** max-steps cap: fantasy library's `MaxSteps` is already wired
  via `AgentConfig.MaxSteps` and passed to fantasy's Agent. Kit-side
  assertion that the cap trips under adversarial models (D1/D2)
  requires FakeLLM.
- **D3** cancel between tool start and tool result:
  `internal/app/app_test.go:TestCancelCurrentStep_cancelsInflightStep`
  covers the app-level case; agent-level covered by
  `TestLoop_ParentCancelDuringTool_Propagates`.
- **D4** tool result exceeds context: needs compaction integration.
- **D5** length stop mid-tool: `TestHandleTurnEnd_LengthEmitsWarning`
  partially covers; extended assertion deferred.
- **D6** provider network error: needs FakeLLM.
- **E3** JSONL export round-trip: `/export` exists but no test adds a
  tool-error item and asserts round-trip.
- **E5** panic logged with stack trace: the `log.Error` call in
  `recoverTool` does emit it to the configured logger. No test asserts
  on `/tmp/kit/kit.log` content yet.
- **E6** no-clipboard surfaces error: `probe.Warning()` produces the
  message and `cmd/root.go` prints it at startup; no assertion that
  `/copy-last` itself emits a visible error when the clipboard path
  is dead during command invocation (current behavior: atotto's error
  is swallowed). Requires wiring the atotto error through as a
  `tea.Msg` back to the model.
- **F1–F3** session persistence failures: untouched.

### §6 Fuzzing

- `FuzzToolResultToLLMInput`, loop-property test, schema-validator
  fuzz: deferred. The foundation they need (`extractToolResultText`,
  loop invariants) is in place; adding them is pure test work and
  appropriate for a second pass.

### §7 Production code changes

- Change (1) panic-recovery wrapper — **done** (`recoverTool`).
- Change (2) per-turn max-steps cap — fantasy's MaxSteps covers this.
  Kit-side test deferred (needs FakeLLM).
- Change (3) soft pre-step context-budget check — deferred. Compaction
  exists; pre-step check does not.
- Change (4) per-tool timeout — **done** (`timeoutTool`).
- Change (5) watchdog for tools that ignore context — **partially
  done**. `timeoutTool` returns in time; the inner goroutine leaks
  until it checks context. Full quarantining not implemented.
- Change (6) `MessageItem.Raw()`/`Role()` — **done**.

## Impact assessment

Shipped work addresses the two most acute user pains from issue #8 and
agent-testing-plan.md:

1. A tool panic no longer kills the kit process. Proven by
   `TestLoop_ToolPanics_Recovered` and `TestRecoverTool_*`.
2. A tool failure's text is now recoverable via `/copy-last` (and
   preserved on the scrollback item for session export). Proven by
   `TestCopyLast_*` and `TestMessageItem_RoleAndRaw`.

The rest is additional robustness (timeout, clipboard probe, selection
keybinds) and tests/fixtures to expand coverage. The deferred items can
land independently without refactoring the foundation.
