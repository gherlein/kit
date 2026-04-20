# agent-testing-plan

A detailed plan for testing `kit`'s agentic loop — specifically, proving that
tool-call failures never crash the process and never force the agent to
abandon the user's prompt. The loop should behave like a resilient system:
surface the failure, feed the failure back to the model, and let the model
decide whether to retry, try a different tool, or give up with a useful
explanation.

Issue #8 (captured in `fix-issue8.md`) is the motivating example: a tool call
failed, the error scrolled past, and the user couldn't even copy the text
out of the TUI to file a bug report. A proper test plan has to cover both
halves of that story:

1. **Robustness** — the agent keeps working when tools misbehave.
2. **Observability** — when something does go wrong, the error is captured,
   renderable, and exportable so the *user* (and the test harness) can act
   on it.

This document proposes the test matrix, the fixtures that make it cheap to
add new cases, and a CI/fuzz story to keep regressions out.

---

## 1. What exists today

Summary of the current test surface (see the research above this plan was
built on; citations are given inline so anyone can verify).

### Covered reasonably well

- **App queue / batching / cancellation.** `internal/app/app_test.go` —
  `TestRun_single`, `TestRun_queued`, `TestQueueDrainOrdering`,
  `TestCancelCurrentStep_cancelsInflightStep`,
  `TestCancelCurrentStep_safeWhenIdle`.
- **App error propagation at the *step* level.**
  `internal/app/app_test.go:TestRun_stepError` — stub prompt returns
  `errors.New("agent exploded")` and we assert the app returns to idle.
  This is the *only* existing test exercising an error path through the
  agent loop.
- **Token / usage accounting.** `internal/app/app_test.go` has good
  coverage for step usage, turn-end usage, cache-token attribution, and
  length-stop warnings.
- **MCP loading.** `internal/tools/mcp_test.go` — timeout on non-existent
  command, graceful failure when all servers are bad, empty config, schema
  conversion.
- **In-process MCP transport.** `internal/tools/inprocess_test.go` — 8
  tests covering validation, execution, reuse, invalid-server detection.
- **Agent MCP lifecycle.** `internal/agent/agent_mcp_test.go` — add /
  remove / add-remove-add, inherited auth handler.
- **Core tools.** `internal/core/bash_test.go` etc. — exercise the tools
  in isolation (command, timeout, sudo, streaming).

### Not covered — the gap this plan fills

No test today exercises any of the following through the full
`Agent.GenerateWithLoopAndStreaming → tool execution → tool_result fed back
→ second LLM step` loop:

- LLM emits a tool call for a **tool that doesn't exist**.
- Tool arguments are **malformed JSON** for the declared schema.
- Tool **panics** during execution.
- Tool **hangs** past a reasonable deadline.
- Tool returns **binary/garbage** that fails to marshal back to the model.
- MCP server crashes **mid-turn** (stdio transport goes away after `Start`
  but before `CallTool`).
- MCP server returns `IsError=true` with a structured error payload.
- OAuth token expires **mid-call**, re-auth fires, original call retries
  (code path exists at `tools/mcp.go:598–603` — untested).
- Context is cancelled **between tool start and tool result** (tool must
  still have its partial output captured).
- The **model itself** returns a tool call sequence that can never resolve
  (e.g., calls the same tool forever, or ping-pongs between two failing
  tools).
- A tool's result **blows the context window** and compaction has to kick
  in mid-turn.
- A tool emits an error whose text **contains ANSI escapes, control
  characters, or invalid UTF-8** — can the TUI render it, and can
  `/copy-last` still yank raw text?

No test injects these through a fake LLM plugged into `fantasy.Agent`;
`mockModel` in `agent_mcp_test.go:19` returns an empty response and is
intentionally minimal. The `stubPrompt` helper in `app_test.go:68`
short-circuits above the agent, so it can test App behavior but cannot
exercise the agent's tool-calling loop.

---

## 2. Failure-mode taxonomy

A complete test plan starts from a **list of the ways the loop can go
wrong**, not from the code. Anything the plan doesn't enumerate doesn't get
tested. Categories below map 1:1 to test groups in §5.

### A. Tool resolution failures (between LLM and tool execution)

| ID  | Scenario                                                                | Expected behavior                                                                                  |
|-----|-------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------|
| A1  | LLM calls an unknown tool name                                          | Return a tool_result with `IsError=true` saying "tool X not found; available: …"; loop continues. |
| A2  | LLM calls a tool that was disabled via extension                        | Tool_result with `IsError=true` and reason; loop continues.                                        |
| A3  | LLM calls a tool with args that fail JSON schema validation            | Tool_result with `IsError=true` and the schema-validator message; loop continues.                  |
| A4  | LLM calls a tool with args that are not even valid JSON                | Tool_result with `IsError=true`; loop continues. (Already handled at `mcp.go:568` for MCP.)        |
| A5  | LLM emits malformed tool_use block (provider/SDK-level parse failure)  | Turn ends with a `TurnEndEvent` that carries a clear error; app returns to idle.                   |

### B. Tool-execution failures (inside the tool body)

| ID  | Scenario                                                      | Expected behavior                                                                             |
|-----|---------------------------------------------------------------|-----------------------------------------------------------------------------------------------|
| B1  | Tool returns `error`                                          | Wrapped into tool_result with `IsError=true`; loop continues.                                 |
| B2  | Tool returns a successful response but with `IsError=true`    | Still fed back; model can recover.                                                            |
| B3  | Tool **panics**                                               | Must be recovered, converted to tool_result, loop continues. Process does not die.            |
| B4  | Tool exceeds execution timeout                                | Tool_result reports "timed out after N"; any partial output is retained; loop continues.      |
| B5  | Tool blocks forever ignoring `ctx.Done()`                     | Loop-level watchdog eventually kills it, reports hard-kill in result; loop continues.         |
| B6  | Tool produces > MAX_TOOL_OUTPUT bytes                         | Output is truncated with a marker and a pointer to where full output is saved (file/buffer). |
| B7  | Tool output is invalid UTF-8                                  | Sanitized and flagged; loop continues; `/copy-last` still works.                              |
| B8  | Tool result is binary / contains ANSI escapes                 | Rendered safely; raw text preserved for copy.                                                 |

### C. MCP transport / server failures

| ID  | Scenario                                                              | Expected behavior                                                                  |
|-----|-----------------------------------------------------------------------|------------------------------------------------------------------------------------|
| C1  | MCP server crashes between tool start and tool result                 | Tool_result with `IsError=true`; loop continues. Future calls retry/reconnect.    |
| C2  | MCP server returns transport-level error (EOF, broken pipe)           | Same as C1. Connection pool reconnects on next call.                               |
| C3  | MCP server returns `IsError: true` with structured content            | `IsError` surfaced verbatim to model.                                              |
| C4  | MCP OAuth token expires during call; re-auth succeeds                 | Call retried automatically (code at `mcp.go:598–603`). Succeeds without user.      |
| C5  | MCP OAuth token expires; re-auth fails                                | Tool_result with `IsError=true`, clear "auth required" message. Loop continues.    |
| C6  | MCP returns a result larger than any sane ceiling                     | Truncated like B6.                                                                 |
| C7  | All MCP servers down at startup                                       | Agent starts with core tools; no crash (current behavior, already tested).         |

### D. Loop-level failures (the orchestration itself)

| ID  | Scenario                                                                         | Expected behavior                                                                         |
|-----|----------------------------------------------------------------------------------|-------------------------------------------------------------------------------------------|
| D1  | Model calls the same failing tool in an infinite loop                            | A per-turn max-steps cap trips, turn ends with a warning the user can see.                |
| D2  | Model ping-pongs two failing tools                                               | Same cap catches it.                                                                      |
| D3  | Context is cancelled between tool start and tool result                          | Completed steps persisted, in-flight tool's partial output captured, error surfaced.      |
| D4  | Tool result exceeds remaining context window                                     | Compaction fires; if insufficient, loop ends with a clear "out of context" error.         |
| D5  | Provider returns length-stop in middle of tool call                              | Already handled — `TestHandleTurnEnd_LengthEmitsWarning`. Extend to assert the turn ends  |
|     |                                                                                  | cleanly and a retry-if-you-want nudge reaches the UI.                                     |
| D6  | Provider returns a network error mid-stream                                      | Partial assistant text preserved, turn ends with a retryable error banner.                |

### E. Observability / UX failures (the "issue #8" class)

| ID  | Scenario                                                                                | Expected behavior                                                                     |
|-----|-----------------------------------------------------------------------------------------|---------------------------------------------------------------------------------------|
| E1  | A tool fails; the error message is renderable in the TUI                                | `RenderToolMessage` produces non-empty output for `IsError=true`.                     |
| E2  | A tool fails; the raw error text is preserved on the `MessageItem`                      | `item.Raw()` returns the uncolored error text (required by `/copy-last`, see §6).     |
| E3  | A tool fails; the error is written to the session log / JSONL export                    | `/export` round-trips the error payload.                                              |
| E4  | A tool fails with an error longer than the visible viewport                             | User can page through it; `/copy-last` yanks the whole thing.                         |
| E5  | A panic in any tool or in the loop is captured and appears in `/tmp/kit/kit.log`        | Structured log line with stack trace.                                                 |
| E6  | `/copy-last` with no clipboard tool available surfaces a visible failure                | Not silent. (See fix-issue8.md fix (4).)                                              |

### F. Session / persistence failures

| ID  | Scenario                                                          | Expected behavior                                                                         |
|-----|-------------------------------------------------------------------|-------------------------------------------------------------------------------------------|
| F1  | Session file becomes unwriteable mid-turn (disk full, perms)      | Warning surfaced, in-memory state preserved, user can continue.                           |
| F2  | Import a malformed session JSONL                                  | Clear error, no crash, app stays interactive.                                             |
| F3  | Resume a session that references a tool which no longer exists    | Works; tool just isn't callable for the remainder of this session.                        |

---

## 3. Design principles for the tests

### 3.1 Exercise the full loop, not just units

The real bugs live at the seams: app ↔ SDK, SDK ↔ fantasy, fantasy ↔ tool,
fantasy ↔ provider. A failure-mode test that doesn't cross those seams
misses the category of bugs we care about. Every test in the failure matrix
above should run against **either**:

- The **App fake LLM** path (`FakeLLM` + real `App` + real tool registry);
  ~most failure modes fit here.
- The **SDK fake LLM** path (`pkg/kit.PromptResult` with a fake model
  injected); a thinner slice, useful when App-level setup is noise.

Avoid `stubPrompt`-style mocks for tool-call tests — they bypass the agent
loop entirely and that's where the bugs are.

### 3.2 Fault injection, not fault hope

Do not rely on "run and hope it fails". Every test injects the specific
failure it's testing:

- A tool whose `Run()` panics on a magic input string.
- A tool whose `Run()` sleeps until the context is cancelled.
- An MCP server that closes its stdout on the third call.
- A fake LLM driver that emits a named tool call in a predetermined
  sequence.

### 3.3 Assert on the *observed contract*, not the internals

For each failure, assert four things:

1. **Process survival.** `t.Fatal` never fires from a panic in a goroutine
   spawned by the loop. Track with a `sync.Once`-guarded recover handler.
2. **Loop continuation (where applicable).** After a tool failure the loop
   performs at least one more LLM step unless the failure is D-class.
3. **Event shape.** The fake LLM's "next step" input contains a
   `tool_result` whose content matches the injected error — byte for byte,
   not "contains the word error".
4. **User-facing artefact.** After the turn, an `AppModel` (or a headless
   renderer stub) produces a scrollback item whose `Role()` is `"error"` or
   `"tool"`, whose `Raw()` contains the injected error string, and whose
   rendered width ≤ terminal width.

Testing all four is what distinguishes "the loop didn't crash" from "the
loop actually recovered and the user can see it and act on it".

### 3.4 Tests are fast or they don't run

Anything using a real subprocess belongs in integration tests with
`-short` skip; the default `go test ./...` must stay under 30s. Use the
**in-process MCP server** pattern from `inprocess_test.go:14` for every
transport test — no stdio subprocess needed.

---

## 4. Fixtures to build

Before writing tests, invest in these reusable pieces. Without them every
test becomes bespoke.

### 4.1 `FakeLLM` — a scriptable `fantasy.LanguageModel`

A minimal driver that the agent can call, which emits a pre-programmed
sequence of assistant/tool-call responses.

```go
// internal/agent/testfakes/fake_llm.go
package testfakes

type FakeStep struct {
    Text           string              // assistant text chunk(s)
    ToolCalls      []FakeToolCall      // tool_use blocks to emit
    FinishReason   fantasy.FinishReason // "stop", "tool_use", "length", ...
    Err            error               // if set, Stream returns this error instead
    DelayMS        int                 // pre-step delay (for cancellation tests)
}

type FakeToolCall struct {
    ID       string
    Name     string
    ArgsJSON string // raw JSON; use invalid JSON to test A4
}

type FakeLLM struct {
    Steps    []FakeStep
    called   int
    Received []fantasy.Message // what the loop passed in on each step
}

func (f *FakeLLM) Stream(ctx context.Context, call fantasy.Call) (…) {
    // Record inputs, replay f.Steps[f.called], advance counter.
    // Honor DelayMS with ctx.Done().
}
```

Now every failure matrix row is a table entry: "give the LLM this sequence,
plug in this tool registry, run the App, assert the observed contract".

### 4.2 `MisbehavingTool` — a tool with injectable failure modes

```go
// internal/agent/testfakes/misbehaving_tool.go
type Mode int
const (
    ModeOK Mode = iota
    ModeReturnError
    ModePanic
    ModeBlockForever
    ModeTimeout
    ModeHugeOutput
    ModeInvalidUTF8
    ModeANSIFlood
)

type MisbehavingTool struct {
    ToolName string
    Mode     Mode
    Delay    time.Duration
    CallLog  []fantasy.ToolCall
}

func (t *MisbehavingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error)
```

One object covers rows B1–B8 in the matrix.

### 4.3 `FlakyMCPServer` — an in-process MCP server with injectable faults

Extends `inprocess_test.go:14`'s `newTestInProcessServer()` pattern. Supports
sequences like:

- Succeed twice, then close the transport (C1, C2).
- Return `IsError=true` with a specific payload (C3).
- Return an OAuth-expired error on the first call, succeed after re-auth
  (C4).

### 4.4 `ScrollbackHarness` — headless TUI assertion helpers

Instead of spinning up Bubble Tea to test what the user would see, build a
headless helper that consumes the same `tea.Msg`s the TUI consumes and
exposes a read-only view over the resulting messages:

```go
type ScrollbackHarness struct {
    app   *app.App
    items []ScrollItem
}

type ScrollItem struct {
    Role   string // "user"/"assistant"/"tool"/"error"/"system"
    Raw    string
    Styled string
}

func (h *ScrollbackHarness) AfterTurn() []ScrollItem
func (h *ScrollbackHarness) LastErrorRaw() string
```

This is what makes row E2 ("raw error text preserved") cheap to assert —
and it validates the data-flow prerequisite for `/copy-last` from
fix-issue8.md.

### 4.5 Golden-file directory

`internal/agent/testdata/` with:

- `steps/*.jsonl` — recorded fake-LLM scripts per scenario.
- `scrollback/*.golden` — expected scrollback after each scenario, so
  rendering regressions show up as a diff.

Golden files beat ad-hoc string matching for the "what does the user see"
half of the contract.

---

## 5. Concrete test cases (mapped to the taxonomy)

The plan is: one `_test.go` file per category, one subtest per row.

### `internal/agent/failure_resolution_test.go` — Category A

- `TestLoop_UnknownToolName_ContinuesWithError` (A1). Fake LLM calls
  `"not_a_tool"`; registry contains only `"bash"`. Assert the second-step
  input contains a tool_result for `"not_a_tool"` with `IsError=true` and
  a message that lists available tools. Assert scrollback has an error
  item whose `Raw()` includes `"not_a_tool"`.
- `TestLoop_DisabledTool_ContinuesWithError` (A2). Same shape but the tool
  is wrapped by a tool-wrapper that vetoes.
- `TestLoop_SchemaValidationFailure_ContinuesWithError` (A3). Tool declares
  `{"a": number}`, LLM sends `{"a": "hello"}`. Either fantasy's validator
  or an explicit pre-check rejects; error gets back to the LLM.
- `TestLoop_InvalidJSONArgs_ContinuesWithError` (A4). Send args
  `{"a": 1,}` (trailing comma). Covers the MCP path at `mcp.go:568` and
  any equivalent for core tools.
- `TestLoop_MalformedToolUseFromProvider_TurnEnds` (A5). Fake LLM returns
  a response that fails fantasy's `tool_use` parsing. Turn ends with a
  `TurnEndEvent` whose error is non-nil and has a recognisable string.

### `internal/agent/failure_execution_test.go` — Category B

- `TestLoop_ToolReturnsError_ContinuesWithError` (B1).
- `TestLoop_ToolReturnsSuccessWithIsError_PropagatesToModel` (B2).
- `TestLoop_ToolPanics_Recovered` (B3). **Key test.** Uses
  `MisbehavingTool{Mode: ModePanic}`. Assert the process survives (outer
  `defer recover()` in the test never trips), tool_result is fed back,
  scrollback shows an error item containing "panic", and
  `/tmp/kit/kit.log` (redirect to `t.TempDir()`) has a stack trace line.
- `TestLoop_ToolTimeout_PartialOutputCaptured` (B4). Tool streams
  "chunk-1\n" then sleeps 5s under a 100ms deadline. Assert tool_result
  contains `"chunk-1"` and `"timed out"`.
- `TestLoop_ToolIgnoresContext_HardKill` (B5). Simulate a tool that
  doesn't watch `ctx.Done()`; rely on the watchdog added as part of this
  plan (see §7, code change 1).
- `TestLoop_ToolHugeOutput_TruncatedWithPointer` (B6). Tool emits 10 MB;
  assert truncation marker and size accurate.
- `TestLoop_ToolInvalidUTF8_SanitizedAndCopyable` (B7). Injects
  `[]byte{0xff, 0xfe, 0x00}`; assert `Raw()` returns replacement chars and
  `/copy-last` returns a valid UTF-8 string.
- `TestLoop_ToolANSIEscapes_RenderedSafely` (B8). Injects
  `"\x1b[31mred\x1b[0m"`; assert the styled render doesn't leak the
  escape outside the styled span and `Raw()` still contains the escape
  (user may want it).

### `internal/agent/failure_mcp_test.go` — Category C

All using `FlakyMCPServer` in-process.

- `TestLoop_MCPServerCrashesMidTurn_ContinuesWithError` (C1).
- `TestLoop_MCPTransportEOF_ReconnectsNextCall` (C2). After the error,
  issue a second tool call in the same turn; assert it succeeds.
- `TestLoop_MCPReturnsIsError_PassedThrough` (C3).
- `TestLoop_MCPOAuthExpired_ReauthRetrySucceeds` (C4). Fills in the
  untested code path at `tools/mcp.go:598–603`.
- `TestLoop_MCPOAuthExpired_ReauthFails_ContinuesWithError` (C5).
- `TestLoop_MCPHugeResult_Truncated` (C6).

### `internal/agent/failure_loop_test.go` — Category D

- `TestLoop_InfiniteFailingToolCall_MaxStepsCaps` (D1). Fake LLM emits a
  tool call to a tool that always errors; repeats forever. Assert the
  turn ends at `MaxSteps` with a clear message. **This requires a
  per-turn step cap.** If one doesn't exist today, add it (see §7, code
  change 2).
- `TestLoop_PingPongFailingTools_MaxStepsCaps` (D2).
- `TestLoop_CancelBetweenToolStartAndResult_PartialPreserved` (D3).
- `TestLoop_ToolResultExceedsContext_CompactionFires` (D4). Requires the
  compaction path; if it doesn't auto-fire today, add a pre-step check
  (§7, code change 3).
- `TestLoop_LengthStopMidTool_TurnEndsCleanly` (D5). Extend the existing
  `TestHandleTurnEnd_LengthEmitsWarning`.
- `TestLoop_ProviderNetworkError_PartialTextPreserved` (D6).

### `internal/ui/scrollback_error_test.go` — Category E

These don't use the live TUI — they use the headless `ScrollbackHarness`
(§4.4) and assert on message-item contents.

- `TestScrollback_ToolError_RendersNonEmpty` (E1).
- `TestScrollback_ToolError_RawPreserved` (E2). **Prerequisite for
  `/copy-last`.** Asserts `item.Raw()` contains the original error text.
- `TestScrollback_ToolError_ExportedInJSONL` (E3). Invoke `/export` in a
  temp dir, read it back, assert the error round-trips.
- `TestScrollback_LongError_FullyPresent` (E4). 2000-char error; all 2000
  chars present in `Raw()`.
- `TestScrollback_ToolPanic_LoggedWithStack` (E5). Tail `kit.log`, expect
  `"panic: "` and at least one `.go:` frame.
- `TestCopyLast_NoClipboardTool_SurfacesError` (E6). Swap out the
  clipboard probe to return "no tool"; invoke `/copy-last`; assert a
  system message with the failure reason is present.

### `internal/app/failure_session_test.go` — Category F

- `TestSession_WriteFails_Warns` (F1). Make the session dir read-only
  after startup.
- `TestSession_ImportMalformedJSONL_Recovers` (F2).
- `TestSession_ResumeWithMissingTool_NonFatal` (F3).

---

## 6. Property tests and fuzzing

A matrix of hand-written cases is the floor, not the ceiling.

### 6.1 Fuzz the tool-result pipeline

```go
// internal/agent/fuzz_tool_result_test.go
func FuzzToolResultToLLMInput(f *testing.F) {
    f.Add("plain", false)
    f.Add("", true)
    f.Add("\x00\xff\x1b[31m", true)
    f.Fuzz(func(t *testing.T, raw string, isError bool) {
        // Build a tool result with arbitrary raw text.
        // Push it through extractToolResultText (agent.go:760) and the
        // message assembly code.
        // Assert: no panic, valid UTF-8 out, IsError preserved, round-trip
        // through session JSONL identity.
    })
}
```

This is cheap and tends to find the edge cases human tests miss
(zero-width joiners, lone surrogates, oversized runs of combining marks).

### 6.2 Property test the step loop

For any sequence of `FakeStep`s (drawn from a small alphabet: "text",
"tool_call success", "tool_call failure", "length", "stop"), the loop
should:

- Always terminate within `MaxSteps + 1` iterations.
- Never cause the process to exit.
- Always produce at least one scrollback item.
- Always emit exactly one `TurnEndEvent` per turn.

Use `gopter` or `rapid` if a dependency is acceptable; a hand-rolled
randomised driver is fine too.

### 6.3 Fuzz schema validation

Given a JSON schema and arbitrary JSON, the schema validator (used in
A3/A4) must never panic and must produce a deterministic error message.

---

## 7. Code changes the tests depend on

Some rows above need behavior that doesn't exist yet. The tests cannot
pass until the behavior exists — these are the production changes the
test plan commits us to.

1. **Panic recovery wrapper at the tool boundary.** In the tool-invocation
   path used by the fantasy agent (either via an explicit wrapper added to
   the tool list in `agent.go:208–215`, or inside `core`/`extensions`
   wrappers), add:

   ```go
   func recoverTool(t fantasy.AgentTool) fantasy.AgentTool {
       return toolFunc(func(ctx context.Context, call fantasy.ToolCall) (resp fantasy.ToolResponse, err error) {
           defer func() {
               if r := recover(); r != nil {
                   stack := debug.Stack()
                   log.Error("tool panic", "tool", t.Info().Name, "panic", r, "stack", string(stack))
                   resp = fantasy.NewTextErrorResponse(fmt.Sprintf("tool %q panicked: %v", t.Info().Name, r))
                   err = nil
               }
           }()
           return t.Run(ctx, call)
       })
   }
   ```

   Wrap every tool (core, MCP, extension) with `recoverTool` before
   handing the slice to `fantasy.NewAgent`.

2. **Per-turn max-steps cap.** The loop already terminates when the model
   stops calling tools; D1/D2 need a safety net for adversarial or
   confused models. Add `Config.MaxStepsPerTurn` (default 50) checked in
   the agent loop between steps, emit a `TurnEndEvent{Reason:
   FinishReasonMaxSteps}` when tripped.

3. **Soft pre-step context-budget check.** Before each LLM call, estimate
   the conversation size and, if close to the model's context limit,
   invoke compaction (existing `internal/compaction/`) or end the turn
   with a clear error. Today this is implicit in provider-side errors;
   D4 wants it explicit.

4. **Per-tool timeout with partial-output capture.** Wrap the tool-run
   context with `context.WithTimeout` using a config value (e.g.
   `Config.ToolTimeout`, default 5 minutes). Tools that stream via the
   existing callback keep their partial output; the wrapper converts
   `context.DeadlineExceeded` into a `TextErrorResponse` that carries
   whatever was accumulated.

5. **Watchdog for tools that ignore context.** A second goroutine started
   by the same wrapper: if the tool hasn't returned `HardKillGrace`
   (default 30s) after `ToolTimeout`, consider the tool stuck. We can't
   actually force-kill a Go goroutine, but we *can* return an error
   response to the loop and mark the tool as quarantined (skip on
   subsequent calls in this turn) so the loop keeps moving. Log the
   incident prominently.

6. **`MessageItem.Raw()` / `Role()`.** Already specified in
   `fix-issue8.md` step (1); required here for E2/E4 and for the
   `ScrollbackHarness` (§4.4).

These are small, local, testable changes; each one unlocks several rows of
the matrix.

---

## 8. CI story

### Standard CI

`go test ./... -race -count=1 -timeout=2m` — must stay green on every PR,
with all of the above tests in-process (no subprocess, no network).

### Integration CI (separate job, `-run Integration` or tag)

- Real stdio MCP subprocesses (the echo server fixture).
- Real provider calls gated on `KIT_ENABLE_LIVE_LLM=1` with a small,
  deterministic prompt and an Anthropic Haiku model.
- Budget: ≤ 5 live-LLM calls per CI run.

### Nightly

- Fuzz corpora built up with `go test -fuzz=. -fuzztime=10m`.
- Stress: 1000-turn randomised-driver run of the property test, any
  goroutine leak reported by `goleak.VerifyTestMain`.

### Flake budget

Zero. A flaky failure-mode test is worse than no test because it trains
developers to click "rerun". If a test flakes, it is fixed or deleted
within the week.

---

## 9. Execution order

Sequenced so each step unblocks the next without a single big-bang PR.

1. **Fixtures first.** Build `FakeLLM`, `MisbehavingTool`,
   `FlakyMCPServer`, `ScrollbackHarness` in `internal/agent/testfakes/`.
   Ship with unit tests of the fixtures themselves (meta-tests are worth
   it here).
2. **Code change (1) — panic recovery.** Ship alone. Add
   `TestLoop_ToolPanics_Recovered` (B3) as the verification.
3. **Code change (6) — `Role()`/`Raw()` on `MessageItem`.** Unblocks the
   whole Category E suite and the `/copy-last` work in fix-issue8.md.
4. **Write Category A and B tests** against the existing loop. Every
   failure these catch is a bug we land a fix for before proceeding.
5. **Code changes (4) and (5) — tool timeout + watchdog.** Add B4 and B5.
6. **Code change (2) — max-steps cap.** Add D1 and D2.
7. **Category C** against `FlakyMCPServer`. Fixes the untested
   OAuth-retry path.
8. **Code change (3) — pre-step context check.** Add D4.
9. **Category E and F.**
10. **Fuzz and property tests.** Ongoing.

---

## 10. Definition of done

This plan is successful when:

1. `go test ./...` covers every row in §2 and stays under 30 s.
2. An intentional panic in any tool produces a scrollback error and does
   not crash the process — demonstrated by a test, not a manual run.
3. An intentional infinite tool loop produces a turn-end event and
   returns the user to the prompt within ~50 steps.
4. Every tool error's raw text is retrievable via `item.Raw()` and is
   round-trippable through `/export`.
5. `/copy-last` (from fix-issue8.md) yanks the exact bytes the test
   injected — proving the user can file bug reports against the kind of
   error the screenshot in issue #8 captured, without resorting to a
   screenshot.
6. Adding a new failure scenario to the matrix takes `< 20` lines:
   declare a `FakeLLM` script, declare a `MisbehavingTool` mode, assert
   on the harness. If it takes more, the fixtures need another pass.
