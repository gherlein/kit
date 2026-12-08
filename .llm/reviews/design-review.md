# Design / Architecture Review — fix-issue-8

Scope: implementation on branch `fix-issue-8` against `docs/DESIGN.md`,
`fix-issue8.md`, and `agent-testing-plan.md`.

---

## ARCHITECTURAL CONCERNS

### HIGH — `timeoutTool` does not preserve partial streamed output
`docs/DESIGN.md` lines 32–34 and `agent-testing-plan.md` change (4), line
533–536 both require: "Tools that stream via the existing callback keep
their partial output; the wrapper converts `context.DeadlineExceeded`
into a `TextErrorResponse` that carries whatever was accumulated."
`internal/agent/tool_wrappers.go:107-117` returns a fresh
`NewTextErrorResponse("tool %q timed out after %s", ...)` and discards
whatever the inner tool may have written to its streaming callback. The
spec-level contract for B4 ("partial output captured") is unmet. The
wrapper has no channel to the streamed bytes because streaming is
emitted through callbacks held in the outer closure, not through the
tool's return value — fixing this requires an explicit
partial-accumulator passed in at wrap time, or reading it off a
per-call buffer. The test `TestLoop_ToolTimeout_ErrorResponse`
(`internal/agent/failure_execution_test.go:58-75`) never asserts
partial output, so the gap is invisible.

### MEDIUM — `wrapToolsForRobustness` wrap order contradicts its own comment
`tool_wrappers.go:122-132` applies `recoverTool(timeoutTool(t, ...))`,
so at call time the sequence is: recover -> timeout-goroutine -> tool.
A panic originating inside the goroutine is caught by the inner
`defer recover()` at line 89-98, which pushes a `result{resp:
NewTextErrorResponse(...), err: nil}` onto `done`. The outer
`recoverTool` only fires if the *synchronous* path panics (it cannot,
because `timeoutTool` never panics in its own code). So "recoverTool
must be the outer wrapper so it also catches panics that happen inside
the timeout goroutine" (line 123-125) is incorrect: the inner goroutine
has its own recover and handles panics on its own. Functionally
harmless today, but the misleading comment will mislead future editors
who rearrange the wrappers.

### MEDIUM — `timeoutTool` goroutine leaks when inner tool ignores context
`tool_wrappers.go:88-102` starts a goroutine and returns as soon as
`callCtx.Done()` fires. If the inner tool ignores `callCtx` (a
misbehaving tool on `ModeBlockForever` can, but most Go code hitting
blocking syscalls can too), that goroutine is wedged until the
syscall unblocks — possibly forever. `done` is buffered (cap 1), so
the goroutine won't block on the send once the inner tool eventually
returns; it will just consume memory until then. `docs/DESIGN.md`
doesn't acknowledge the leak; `agent-testing-plan.md` §7 change 5 names
this as a known limitation ("We can't actually force-kill a Go
goroutine … mark the tool as quarantined"). That quarantine mechanism
is **not** implemented — row B5 in §2 is unmet. At minimum, a comment
at `tool_wrappers.go:100` acknowledging the leak and pointing to the
deferral is warranted.

---

## CONTRACT / INTERFACE ISSUES

### LOW — `MessageItem.Role()`/`Raw()` contract is coherent across types
Every concrete type in `internal/ui/message_items.go` implements the new
methods: `TextMessageItem` (55-61), `StreamingMessageItem` (150-157),
`StreamingBashOutputItem` (254-270), `SystemMessageItem` (384-391).
Grep confirms only four MessageItem concrete types exist (verified by
`Render(width int)` signature search). `TestMessageItem_RoleAndRaw`
(`scrolllist_role_raw_test.go:12-89`) enforces the "Raw never contains
ANSI escapes" subcontract. Good.

### NIT — `StreamingBashOutputItem.Raw()` mutates "tool" semantics
`message_items.go:260-270` prepends `"$ "` and `"[stderr] "` prefixes.
That is synthetic text the tool never produced. It's the right choice
for /copy-last (self-describing when pasted), but strictly "Raw
returns unstyled text" is slightly stretched. Document it at the
interface site.

### NIT — `wrappedTool.ProviderOptions`/`SetProviderOptions` delegation
`tool_wrappers.go:28-30` delegates straight through to `w.inner`. Correct,
assuming fantasy's agent calls these on the outermost wrapper — which
it does, since `wrapToolsForRobustness` returns the wrappers as the
registered tools. No issue.

### LOW — `"any"` filter in `handleCopyLastCommand` is undocumented
`model.go:3586-3587` adds an `"any"` branch that matches all roles
including `"user"`. `fix-issue8.md:166-185`, `docs/DESIGN.md:43-48`,
and the slash-command description (`commands.go:57`) all omit it. Either
document it or delete it.

---

## CONCURRENCY / ERROR-PATH

### MEDIUM — Parent-cancel-vs-deadline disambiguation is fragile
`tool_wrappers.go:112`:

```go
if errors.Is(callCtx.Err(), context.DeadlineExceeded)
   && !errors.Is(ctx.Err(), context.Canceled) { ... }
```

The race: if both parent cancel and the local deadline fire at
essentially the same tick, `callCtx.Err()` is `DeadlineExceeded`
(whichever first), but `ctx.Err()` may already be `Canceled`. The
guard correctly prefers "propagate parent cancellation over silent
deadline". But if the deadline fires marginally before the parent
cancel, `ctx.Err()` is still nil and we return a deadline error even
though the user just hit Esc. Test
`TestTimeoutTool_PropagatesParentCancellation`
(`tool_wrappers_test.go:117-140`) only covers the clearly-cancelled
case. Low probability, but the order-sensitivity deserves a comment.

### MEDIUM — Error-path end-to-end chain is correct on paper but untested
Walking the DESIGN.md data-flow (lines 66-99) through the code:
(a) `recoverTool` → `fantasy.NewTextErrorResponse(...)` with
`IsError=true` — `tool_wrappers.go:56`. ✓
(b) fantasy loop converts this to a tool_result message (implicit in
library). ✓
(c) `OnToolResult` callback (`agent.go:585`) calls
`extractToolResultText` which reads `.Content` and `.IsError`. ✓
(d) `printToolResult` (`model.go:2956-2971`) assigns role "error" when
`IsError=true` and preserves `evt.Result` as Raw. ✓
(e) `/copy-last error` walks messages backward and yanks Raw. ✓

No test traverses (a)→(e) with a real panic or timeout driving the
chain. `TestLoop_ToolPanics_Recovered` stops at (a);
`TestCopyLast_FilterError` stubs at (e). The absence of a seam test
matches the gap `agent-testing-plan.md` §5.4 (`ScrollbackHarness`)
explicitly called out — the harness isn't built, and rows E1-E6 of the
matrix are unmet. This is the biggest hole in the rigor story.

---

## CODE QUALITY

### LOW — `_ = agent` stylistic noise
`agent_wrappers_integration_test.go:44` uses `_ = agent` to suppress
the unused variable, then the following commentary explains why the
test doesn't actually assert anything interesting. The test is mostly
documentation. Either remove or make it actually assert the wrap
happens (e.g. expose a `toolsForTest()` accessor behind
`//go:build testing`).

### LOW — Comments generally explain WHY
`tool_wrappers.go:36-43` and `message_items.go:25-34` both cite issue
#8 and explain intent. Complies with CLAUDE.md.

### NIT — `wrappedTool.inner` never read after construction
`tool_wrappers.go:24, 28-30` keeps `inner` only for delegation of the
three Info/Options methods. Functionally fine; slight redundancy given
`Info()` is also captured as `toolName` separately in both wrappers
(lines 45 and 75). Not worth fixing.

---

## TEST RIGOR

### HIGH — Tests exercise wrappers, not the observed contract
`agent-testing-plan.md` §3.3 requires asserting four things per failure
(process survival, loop continuation, event shape, user-facing
artefact). The current tests assert only the wrapper output shape:
- `TestLoop_ToolPanics_Recovered` checks the recovered `ToolResponse`
  but never drives fantasy's loop or the UI. No assertion that the
  next LLM step sees a `tool_result` whose `.Content` equals
  `resp.Content` byte-for-byte. (§3.3 item 3.)
- No test asserts the scrollback item emitted by `printToolResult`
  carries `Role() == "error"` and `Raw()` contains the panic message.
  (§3.3 item 4.) This is the entire point of issue #8.
- `TestNewAgent_AppliesToolSafetyWrappersToCoreTools` is
  self-admittedly weak: it relies on the provider string failing,
  falls back to wrapping directly, and ends with `_ = agent`.

### MEDIUM — No test for B6/B7/B8 (huge/invalid-UTF8/ANSI)
`MisbehavingTool` supports these modes
(`testfakes/misbehaving_tool.go:146-162`) but
`failure_execution_test.go` only covers huge output, and even then
only checks "not rejected". Invalid-UTF-8 (B7) is the row that gates
"/copy-last still works on sanitised text", which is a DESIGN
requirement.

### LOW — `fakeTool` duplicates `MisbehavingTool{Mode:ModeOK,...}`
`tool_wrappers_test.go:17-28` introduces a second test tool. Comment at
line 13-16 explains why (don't depend on fixtures the wrappers
protect). The justification is sound but weakens over time — every new
wrapper feature tempts someone to pull in `MisbehavingTool` "just for
one mode".

---

## SUMMARY

The scaffolding is sound: `MessageItem` interface extension is clean,
every concrete type satisfies it, `/copy-last` threads roles and raw
text end-to-end, and `recoverTool` is correctly shaped.

The gaps are:

1. **HIGH: Partial output on timeout is not captured** (spec unmet,
   `tool_wrappers.go:107-117`).
2. **HIGH: Tests stop at the wrapper boundary**; no seam tests drive a
   panic/timeout through agent → app → scrollback → /copy-last. The
   ScrollbackHarness promised in `agent-testing-plan.md` §4.4 is not
   built.
3. **MEDIUM: Goroutine leak on ctx-ignoring tools** acknowledged in the
   spec as "no test, no quarantine" — matching implementation, but
   undocumented in code (`tool_wrappers.go:100`).
4. **MEDIUM: Wrap-order comment** at `tool_wrappers.go:123-125` is
   misleading about where panic recovery happens.
5. **LOW: "any" filter** in /copy-last is undocumented.
6. **LOW: Wrapper comment** on `StreamingBashOutputItem.Raw()` stretches
   "unstyled text".

Nothing is unsafe; nothing crashes the process; the primary user story
(file a bug report with a copied tool error) works for the cases the
tests cover. The implementation satisfies the letter of DESIGN sections
"Agent loop" and "Scrollback / TUI" for the in-scope items, but the
test plan in `agent-testing-plan.md` §2–§5 is materially incomplete —
rows B4 (partial), B5, B7, B8, C1-C6, D1-D6, E1-E6, F1-F3 are all
unmet. `docs/DESIGN.md` §Verification ("every row in §2 has a
corresponding test … or a tracked deferral in
`.llm/reviews/deferred.md`") is not satisfied unless `deferred.md`
enumerates them.

Recommended before merge: fix HIGH #1 (partial output) or add it to
`deferred.md` with rationale; build at least one end-to-end test
that drives a panic through the full chain to validate the issue-#8
user story (HIGH #2); fix the misleading comment in
`wrapToolsForRobustness`.
