# DESIGN — Robust agentic loop + TUI copy/observability

This document consolidates two specs in the repository root:

- `fix-issue8.md` — TUI selection/copy problems from mark3labs/kit issue #8.
- `agent-testing-plan.md` — detailed test strategy for the agentic loop,
  with production changes the tests depend on.

Specs are authoritative. When this doc and those specs disagree, the
specs win and this doc should be updated.

## Goals

1. **Robustness.** A misbehaving tool (error, panic, hang, huge output,
   invalid UTF-8, MCP transport death, OAuth expiry, infinite-call loop)
   must never crash `kit` and must never force the agent to abandon the
   user's prompt. Every failure is surfaced to the LLM as a tool result
   so the model can recover or choose to stop cleanly.
2. **Observability.** When a failure does occur, the user must be able to
   see it, copy it, and export it. Issue #8 is the motivating case — a
   tool error appeared on screen but could not be selected or pasted
   into a bug report.

## Architecture touchpoints

### Agent loop (`internal/agent/agent.go`)

- `AgentConfig` gains `ToolTimeout` and `MaxStepsPerTurn` fields.
- `NewAgent` wraps every tool (core + MCP + extension) with:
  1. `recoverTool` — converts panics to tool-error responses.
  2. `timeoutTool` — applies `ToolTimeout` via `context.WithTimeout` and
     preserves any streamed output if the deadline fires.
- These wrappers live in a new file `internal/agent/tool_wrappers.go`.
- The loop honors `MaxStepsPerTurn` as a hard cap. If a model
  ping-pongs failing tools it ends with a `TurnEndEvent` whose stop
  reason is `FinishReasonMaxSteps`.

### Scrollback / TUI (`internal/ui/`)

- `MessageItem` interface (`scrolllist.go:13`) gains `Role() string` and
  `Raw() string`. Every concrete type implements both.
- `/copy-last` slash command (`commands.go`, `model.go`) yanks the raw
  text of the most recent matching item via `clipboard.CopyToClipboard`.
  Filters: empty (last non-user), `assistant`, `tool`, `error`, `user`,
  `all`.
- Mouse-drag selection no longer auto-copies on release; an explicit
  `ctrl+shift+c` / `y` keybind copies, `esc` cancels.
- A `clipboard.Probe()` runs at startup and posts a system message when
  no working clipboard path is found.

### Fixtures (`internal/agent/testfakes/`)

New package containing:

- `FakeLLM` — scriptable `fantasy.LanguageModel` that emits a
  pre-programmed sequence of `FakeStep`s. Records everything the loop
  sent back to it.
- `MisbehavingTool` — configurable tool with failure modes: error,
  panic, block forever, timeout, huge output, invalid UTF-8, ANSI.
- `FlakyMCPServer` — in-process MCP server with injectable faults.
- `ScrollbackHarness` — headless consumer of `tea.Msg` streams that
  exposes `[]ScrollItem{Role,Raw,Styled}` for assertions.

## Data flow — tool failure path

```
LLM emits tool_use
       │
       ▼
fantasy.Agent looks up the tool by name
       │
       ├─── not found ──► synthetic tool_result with IsError=true,
       │                   listing available tools (new in this work)
       ▼
tool wrapped by recoverTool + timeoutTool
       │
       ├─── tool panics ──► recoverTool converts to NewTextErrorResponse
       │                     + logs stack trace to kit.log
       ├─── deadline exceeded ──► timeoutTool converts to
       │                     NewTextErrorResponse, retaining partial
       │                     streamed output
       ▼
tool_result returned to fantasy.Agent
       │
       ▼
OnToolResult callback (agent.go:538) fires even on error —
extractToolResultText pulls the raw text and IsError flag
       │
       ▼
App emits ToolResultEvent ── UI renders via tool_renderers.go
       │
       ▼
Scrollback item carries Raw() text → selectable, /copy-last-able,
exportable via /export
       │
       ▼
Next LLM step sees the tool_result in its input messages ──
model can retry, switch tools, or stop with a message the user sees.
```

## Non-goals (for this milestone)

- Replacing alt-screen mode with inline mode (fix-issue8 fix 5).
  Architectural lever, out of scope here.
- Rewriting the selection engine to cover the input prompt box
  (fix-issue8 fix 3, Option B). Option A — documenting Shift-drag — is
  included.
- Perfect compaction under context pressure (agent-testing-plan
  change 3). The pre-step check and a clear error are in scope; the
  compaction path itself is pre-existing.

## Risks and mitigations

- **Fantasy library already handles tool lookup.** Wrapping tools with
  `recoverTool` at our layer is safe, but we need to confirm panic
  recovery is not already happening upstream (a double-recover is
  harmless; the test asserts the behavior regardless of who recovers).
- **Bubble Tea mouse events change across versions.** Existing mouse
  branches in `model.go` target charm.land/bubbletea/v2. Changes to
  release/click handling are guarded by the existing type switches.
- **MCP OAuth-retry tests require live retry logic at `mcp.go:598–603`.**
  If that retry code path changes during this work, tests catch it.

## Verification

- `task test` passes with race detector, under 30 s wall clock.
- `task build` succeeds.
- New failure-mode tests run in-process (no subprocess, no network).
- Live-LLM integration tests are gated behind a build tag and off by
  default.
- Every row in `agent-testing-plan.md` §2 has a corresponding test in
  the repository or a tracked deferral in `.llm/reviews/deferred.md`.
